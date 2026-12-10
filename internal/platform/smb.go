package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	smb2 "github.com/cloudsoda/go-smb2"
)

func smbEndpoint(raw string) (*url.URL, error) {
	if !strings.Contains(raw, "://") {
		raw = "smb://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "smb" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || (u.Path != "" && u.Path != "/") || strings.ContainsAny(u.Host, "\\\x00 ") {
		return nil, errors.New("SMB 服务器应为主机或 IP，可带端口；共享名请单独填写")
	}
	port := u.Port()
	if port == "" {
		port = "445"
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return nil, errors.New("SMB 端口无效")
	}
	return &url.URL{Scheme: "smb", Host: net.JoinHostPort(strings.ToLower(u.Hostname()), strconv.Itoa(n))}, nil
}

func safeSMBKey(key string) bool {
	if !safeKey(key) || strings.ContainsAny(key, ":*?\"<>|") {
		return false
	}
	for _, part := range strings.Split(key, "/") {
		if strings.TrimRight(part, ". ") != part || strings.ContainsAny(part, "\r\n\t") {
			return false
		}
		for _, r := range part {
			if r < 32 {
				return false
			}
		}
		stem := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if stem == "CON" || stem == "PRN" || stem == "AUX" || stem == "NUL" || len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '1' && stem[3] <= '9' {
			return false
		}
	}
	return true
}
func validSMBLocation(l Library) bool {
	_, err := smbEndpoint(l.Endpoint)
	return err == nil && safeSMBKey(l.Share) && !strings.Contains(l.Share, "/") && safeSMBKey(l.Prefix) && len(l.Domain) <= 255 && !strings.ContainsAny(l.Domain, "/\\\x00\r\n")
}
func (s *Server) validateSMB(l *Library) error {
	u, err := smbEndpoint(l.Endpoint)
	if err != nil {
		return err
	}
	l.Endpoint = u.String()
	l.Share = strings.TrimSpace(l.Share)
	l.Domain = strings.TrimSpace(l.Domain)
	l.Prefix = strings.Trim(l.Prefix, "/")
	if l.Prefix == "" {
		l.Prefix = "jianjia/" + l.ID
	}
	if !validSMBLocation(*l) {
		return errors.New("SMB 共享名、录像目录或域无效；请使用独立的相对目录")
	}
	c, err := s.storageCredential(*l)
	if l.Username == "" && (err != nil || c.Username == "") {
		return errors.New("请填写 SMB 用户名和密码")
	}
	libs, err := readAll[Library](s.store, "libraries")
	if err != nil {
		return err
	}
	for _, other := range libs {
		v, e := smbEndpoint(other.Endpoint)
		if other.ID == l.ID || other.Type != "smb" || e != nil || v.Host != u.Host || !strings.EqualFold(other.Share, l.Share) {
			continue
		}
		a, b := strings.ToLower(l.Prefix)+"/", strings.ToLower(other.Prefix)+"/"
		if strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
			return errors.New("同一 SMB 共享中的录像库目录不能重叠")
		}
	}
	l.Path, l.Bucket, l.Region, l.Identity = "", "", "", ""
	l.PathStyle = false
	l.State = "unchecked"
	return nil
}

// Each operation owns its connection. Closing a playback reader also closes
// its SMB session; cancellation interrupts both file I/O and negotiation.
type smbClient struct {
	share   *smb2.Share
	session *smb2.Session
	conn    net.Conn
	stop    func() bool
	prefix  string
}

func smbError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, fs.ErrNotExist) {
		return fs.ErrNotExist
	}
	if errors.Is(err, fs.ErrPermission) {
		return errors.New("SMB 无访问权限，请检查账号及共享权限")
	}
	// Server errors can include paths or authentication details. Do not expose them.
	return errors.New("SMB 操作失败，请检查网络、共享目录、账号及读写权限")
}
func (s *Server) smb(ctx context.Context, l Library) (*smbClient, error) {
	if !validSMBLocation(l) {
		return nil, errors.New("SMB 地址或录像目录无效")
	}
	c, err := s.storageCredential(l)
	if err != nil {
		return nil, err
	}
	u, _ := smbEndpoint(l.Endpoint)
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, smbError(ctx, err)
	}
	deadline := time.Now().Add(5 * time.Minute)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	client := &smbClient{conn: conn, prefix: l.Prefix}
	client.stop = context.AfterFunc(ctx, func() { _ = conn.Close() })
	d := smb2.Dialer{Initiator: &smb2.NTLMInitiator{User: c.Username, Password: c.Password, Domain: l.Domain}}
	client.session, err = d.DialConn(ctx, conn, u.Host)
	if err == nil {
		client.share, err = client.session.WithContext(ctx).Mount(l.Share)
	}
	if err != nil {
		client.Close()
		return nil, smbError(ctx, err)
	}
	return client, nil
}
func (c *smbClient) Close() error {
	c.stop()
	_ = c.conn.SetDeadline(time.Now().Add(2 * time.Second))
	if c.share != nil {
		_ = c.share.WithContext(context.Background()).Umount()
	}
	if c.session != nil {
		_ = c.session.WithContext(context.Background()).Logoff()
	}
	return c.conn.Close()
}
func smbPath(p string) string { return strings.ReplaceAll(p, "/", "\\") }
func smbPlain(fi os.FileInfo) bool {
	if stat, ok := fi.(*smb2.FileStat); ok && stat.FileAttributes&0x400 != 0 {
		return false
	} // all reparse points
	return fi.Mode()&os.ModeType == 0 || fi.IsDir() && fi.Mode()&os.ModeSymlink == 0 && fi.Mode()&os.ModeIrregular == 0
}

// Check every component, including the library root. Never follow a remote
// symlink/junction, and never delete a directory through the object interface.
func (c *smbClient) target(key string, createParents bool) (string, error) {
	if key != "" && !safeSMBKey(key) {
		return "", errors.New("SMB 文件路径无效")
	}
	full := c.prefix
	if key != "" {
		full += "/" + key
	}
	parts := strings.Split(full, "/")
	for i := range parts {
		p := smbPath(strings.Join(parts[:i+1], "/"))
		fi, err := c.share.Lstat(p)
		dir := i < len(parts)-1 || key == ""
		if errors.Is(err, fs.ErrNotExist) {
			if dir && createParents {
				if err = c.share.Mkdir(p, 0700); err != nil {
					return "", err
				}
				fi, err = c.share.Lstat(p)
			} else if !dir {
				return smbPath(full), nil
			}
		}
		if err != nil {
			return "", err
		}
		if !smbPlain(fi) || dir && !fi.IsDir() || !dir && fi.IsDir() {
			return "", errors.New("SMB 目标类型无效或包含链接")
		}
	}
	return smbPath(full), nil
}

type smbReader struct {
	io.ReadCloser
	client *smbClient
}

func (r *smbReader) Close() error { err := r.ReadCloser.Close(); _ = r.client.Close(); return err }
func (s *Server) readSMB(ctx context.Context, l Library, key string) (io.ReadCloser, error) {
	c, err := s.smb(ctx, l)
	if err != nil {
		return nil, err
	}
	p, err := c.target(key, false)
	var f *smb2.File
	if err == nil {
		f, err = c.share.Open(p)
	}
	if err != nil {
		c.Close()
		return nil, smbError(ctx, err)
	}
	return &smbReader{ReadCloser: f, client: c}, nil
}
func (s *Server) writeSMB(ctx context.Context, l Library, key string, r io.Reader, size int64) error {
	if size < 0 {
		return errors.New("SMB 文件大小无效")
	}
	c, err := s.smb(ctx, l)
	if err != nil {
		return err
	}
	defer c.Close()
	p, err := c.target(key, true)
	if err != nil {
		return smbError(ctx, err)
	}
	tmp := p + ".writing-" + uid()
	f, err := c.share.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return smbError(ctx, err)
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = c.share.WithContext(clean).Remove(tmp)
	}()
	n, err := io.Copy(f, io.LimitReader(r, size+1))
	if err == nil && n != size {
		err = io.ErrUnexpectedEOF
	}
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	if err == nil {
		_, err = c.target(key, false)
	}
	if err == nil {
		err = c.share.Rename(tmp, p)
	}
	return smbError(ctx, err)
}
func (s *Server) deleteSMB(ctx context.Context, l Library, key string) error {
	c, err := s.smb(ctx, l)
	if err != nil {
		return err
	}
	defer c.Close()
	p, err := c.target(key, false)
	if err == nil {
		err = c.share.Remove(p)
	}
	return smbError(ctx, err)
}
func (s *Server) smbManifests(ctx context.Context, l Library, visit func(string) error) error {
	c, err := s.smb(ctx, l)
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err = c.target("", false); err != nil {
		return smbError(ctx, err)
	}
	queue := []string{""}
	count := 0
	for len(queue) > 0 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		key := queue[0]
		queue = queue[1:]
		full := l.Prefix
		if key != "" {
			full += "/" + key
		}
		files, err := c.share.ReadDir(smbPath(full))
		if err != nil {
			return smbError(ctx, err)
		}
		for _, fi := range files {
			child := path.Join(key, fi.Name())
			if !safeSMBKey(child) || !smbPlain(fi) {
				continue
			}
			if fi.IsDir() {
				count++
				if count > 100000 {
					return fmt.Errorf("SMB 目录过多，无法重建索引")
				}
				queue = append(queue, child)
			} else if strings.HasSuffix(child, ".meta.json") {
				if err = visit(child); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
