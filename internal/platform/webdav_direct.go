package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"time"
)

// Persist intent before PUT so a retry after interruption can distinguish our
// partial upload from an unrelated file. Secrets and response bodies stay out.
type webdavUpload struct {
	LibraryID string `json:"library_id"`
	Key       string `json:"key"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Endpoint  string `json:"endpoint"`
	Prefix    string `json:"prefix"`
	Username  string `json:"username"`
}

func (s *Server) forgetWebDAVUpload(id string) error {
	_, err := s.store.db.Exec("DELETE FROM records WHERE kind='webdav_uploads' AND id=?", id)
	return err
}

func (s *Server) writeWebDAVDirect(ctx context.Context, c *webdavClient, l Library, key string, reader io.Reader, size int64, sha string) error {
	if size < 0 {
		return errors.New("WebDAV 文件大小无效")
	}
	if sha == "" {
		// Metadata callers have no digest; buffer only the bounded manifest, never
		// a video. This also makes manifest retries immutable and verifiable.
		if size > 1<<20 {
			return errors.New("WebDAV 直写大文件需要 SHA-256 校验值")
		}
		raw, err := io.ReadAll(io.LimitReader(reader, size+1))
		if err != nil {
			return err
		}
		if int64(len(raw)) != size {
			return errors.New("WebDAV 文件大小不符")
		}
		h := sha256.Sum256(raw)
		sha = hex.EncodeToString(h[:])
		reader = bytes.NewReader(raw)
	}
	if !validDigest(sha) {
		return errors.New("WebDAV 文件校验值无效")
	}
	if err := c.prepareWrite(ctx, l, key); err != nil {
		return err
	}
	id := stable(l.ID + ":" + key)
	want := webdavUpload{LibraryID: l.ID, Key: key, Size: size, SHA256: sha, Endpoint: l.Endpoint, Prefix: l.Prefix, Username: c.username}
	var pending webdavUpload
	pendingErr := s.store.get("webdav_uploads", id, &pending)
	if pendingErr != nil && !errors.Is(pendingErr, sql.ErrNoRows) {
		return errors.New("无法读取 WebDAV 上传状态")
	}
	owned := pendingErr == nil
	if owned && pending != want {
		return errors.New("已有未完成的 WebDAV 上传与本次内容冲突")
	}
	entries, err := c.properties(ctx, key, "0", false)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil {
		for _, entry := range entries {
			if entry.collection {
				return errors.New("禁止覆盖 WebDAV 目录")
			}
		}
		if err = s.verifyObject(ctx, l, key, size, sha); err == nil {
			return s.forgetWebDAVUpload(id)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !owned {
			return errors.New("WebDAV 目标已存在且内容不同，已拒绝覆盖")
		}
		if err = c.remove(ctx, key); err != nil {
			return fmt.Errorf("未完成的 WebDAV 文件清理失败：%w", err)
		}
	}
	if err = s.store.put("webdav_uploads", id, want); err != nil {
		return errors.New("无法登记 WebDAV 上传，本地文件已保留")
	}
	// Only delete after this request may have written data. 412 means another
	// writer created the target; its file must never be cleaned up as ours.
	mayHaveWritten := true
	complete := false
	defer func() {
		if complete {
			return
		}
		if !mayHaveWritten {
			_ = s.forgetWebDAVUpload(id)
			return
		}
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if c.remove(clean, key) == nil {
			_ = s.forgetWebDAVUpload(id)
		}
	}()
	limited := &io.LimitedReader{R: reader, N: size}
	resp, err := c.request(ctx, "PUT", c.objectURL(key, false), limited, size, map[string]string{"Content-Type": "application/octet-stream", "If-None-Match": "*"})
	if err != nil {
		return err
	}
	closeWebDAVResponse(resp)
	if resp.StatusCode == http.StatusPreconditionFailed {
		mayHaveWritten = false
		return errors.New("WebDAV 目标被其他写入占用，已拒绝覆盖")
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("WebDAV 直写上传失败：%w", webdavStatus(resp.StatusCode))
	}
	if limited.N != 0 {
		return io.ErrUnexpectedEOF
	}
	var extra [1]byte
	if n, e := reader.Read(extra[:]); n != 0 || e != io.EOF {
		return errors.New("WebDAV 上传文件大小不符")
	}
	if err = s.verifyObject(ctx, l, key, size, sha); err != nil {
		return fmt.Errorf("WebDAV 直写回读校验失败：%w", err)
	}
	complete = true
	if err = s.forgetWebDAVUpload(id); err != nil {
		return errors.New("WebDAV 上传完成，但状态保存失败；重试会复用已校验文件")
	}
	return nil
}
