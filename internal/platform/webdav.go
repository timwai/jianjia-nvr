package platform

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

func remoteLibrary(l Library) bool { return l.Type == "s3" || l.Type == "webdav" || l.Type == "smb" }
func directWebDAV(l Library) bool  { return l.Type == "webdav" && l.WebDAVWriteMode == "direct" }
func validWebDAVWriteMode(mode string) bool {
	return mode == "" || mode == "atomic" || mode == "direct"
}

// Endpoint paths are decoded once by net/url; construct every child with URL.Path
// so camera names containing spaces, Unicode, # or % remain single path segments.
func webdavEndpoint(endpoint string) (*url.URL, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("WebDAV 地址应为不含账号、查询参数或片段的 http(s)://主机/目录")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if u.Path != "" && (!strings.HasPrefix(u.Path, "/") || path.Clean(u.Path) != u.Path || strings.ContainsAny(u.Path, "\\\x00")) {
		return nil, errors.New("WebDAV 服务目录无效")
	}
	u.Host = strings.ToLower(u.Host)
	u.RawPath = ""
	return u, nil
}

func (s *Server) validateWebDAV(l *Library) error {
	l.Share, l.Domain = "", ""
	if !validWebDAVWriteMode(l.WebDAVWriteMode) {
		return errors.New("WebDAV 写入方式无效")
	}
	u, err := webdavEndpoint(l.Endpoint)
	if err != nil {
		return err
	}
	l.Endpoint = u.String()
	l.Prefix = strings.Trim(l.Prefix, "/")
	if l.Prefix == "" {
		l.Prefix = "jianjia/" + l.ID
	}
	if !safeKey(l.Prefix) {
		return errors.New("WebDAV 录像目录无效")
	}
	credential, err := s.storageCredential(*l)
	if l.Username == "" && (err != nil || credential.Username == "") {
		return errors.New("配置中找不到 WebDAV 用户名和密码的凭据引用")
	}
	libs, err := readAll[Library](s.store, "libraries")
	if err != nil {
		return err
	}
	root := u.Path + "/" + l.Prefix + "/"
	for _, other := range libs {
		if other.ID == l.ID || other.Type != "webdav" {
			continue
		}
		v, err := webdavEndpoint(other.Endpoint)
		if err != nil || v.Scheme != u.Scheme || v.Host != u.Host {
			continue
		}
		otherRoot := v.Path + "/" + other.Prefix + "/"
		if strings.HasPrefix(root, otherRoot) || strings.HasPrefix(otherRoot, root) {
			return errors.New("同一 WebDAV 服务中的录像库目录不能重叠")
		}
	}
	l.Path, l.Bucket, l.Region, l.Identity = "", "", "", ""
	l.PathStyle = false
	l.State = "unchecked"
	return nil
}

type webdavClient struct {
	base       *url.URL
	username   string
	password   string
	client     *http.Client
	readClient *http.Client
	transport  *http.Transport
}

type webdavClientEntry struct {
	endpoint, prefix, credentialRef string
	client                          *webdavClient
}

func (s *Server) webdav(l Library) (*webdavClient, error) {
	u, err := webdavEndpoint(l.Endpoint)
	if err != nil || !safeKey(l.Prefix) {
		return nil, errors.New("WebDAV 地址或录像目录无效")
	}
	credential, err := s.storageCredential(l)
	if err != nil || credential.Username == "" {
		return nil, errors.New("WebDAV 凭据不可用")
	}
	u.Path += "/" + l.Prefix
	s.storageMu.Lock()
	defer s.storageMu.Unlock()
	if entry, ok := s.webdavClients[l.ID]; ok {
		if entry.endpoint == l.Endpoint && entry.prefix == l.Prefix && entry.credentialRef == l.CredentialRef && entry.client.username == credential.Username && entry.client.password == credential.Password {
			return entry.client, nil
		}
		entry.client.transport.CloseIdleConnections()
		entry.client.readClient.CloseIdleConnections()
	}
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment, DialContext: (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext, ResponseHeaderTimeout: 20 * time.Second, IdleConnTimeout: 90 * time.Second, MaxIdleConns: 16, MaxIdleConnsPerHost: 8, TLSHandshakeTimeout: 10 * time.Second, ForceAttemptHTTP2: true}
	c := &webdavClient{base: u, username: credential.Username, password: credential.Password, transport: transport, readClient: newDAVReadClient()}
	// DAV mutations never follow redirects. Read-only redirects use a separate
	// credential-stripping client with public-address checks.
	c.client = &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if s.webdavClients == nil {
		s.webdavClients = map[string]webdavClientEntry{}
	}
	s.webdavClients[l.ID] = webdavClientEntry{l.Endpoint, l.Prefix, l.CredentialRef, c}
	return c, nil
}

func (c *webdavClient) objectURL(key string, collection bool) *url.URL {
	u := *c.base
	if key != "" {
		u.Path += "/" + key
	}
	if collection {
		u.Path += "/"
	}
	return &u
}

func (c *webdavClient) request(ctx context.Context, method string, u *url.URL, body io.Reader, size int64, headers map[string]string) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, errors.New("WebDAV 请求配置无效")
	}
	if body != nil {
		r.ContentLength = size
	}
	r.SetBasicAuth(c.username, c.password)
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	resp, err := c.client.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Do not persist server-controlled response bodies, credential-bearing
		// URLs, or transport details in jobs/alerts.
		return nil, errors.New("WebDAV 连接失败，请检查地址、网络或 TLS 证书")
	}
	return resp, nil
}

func closeWebDAVResponse(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
	_ = resp.Body.Close()
}

func webdavStatus(code int) error {
	switch code {
	case http.StatusNotFound:
		return fs.ErrNotExist
	case http.StatusUnauthorized, http.StatusForbidden:
		return errors.New("WebDAV 授权失败或无访问权限")
	case http.StatusInsufficientStorage:
		return errors.New("WebDAV 服务器存储空间不足")
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return errors.New("WebDAV 写入或目录操作返回重定向，请填写最终服务地址；读取支持安全重定向")
	default:
		return fmt.Errorf("WebDAV 请求失败（HTTP %d）", code)
	}
}

func (c *webdavClient) read(ctx context.Context, key string) (io.ReadCloser, error) {
	resp, _, err := c.readRequest(ctx, "GET", key, nil, nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		closeWebDAVResponse(resp)
		return nil, webdavStatus(resp.StatusCode)
	}
	return resp.Body, nil
}

type davProp struct {
	ResourceType struct {
		Collection *struct{} `xml:"DAV: collection"`
	} `xml:"DAV: resourcetype"`
	Length string `xml:"DAV: getcontentlength"`
}

type davResponse struct {
	Href     string `xml:"DAV: href"`
	Status   string `xml:"DAV: status"`
	Propstat []struct {
		Status string  `xml:"DAV: status"`
		Prop   davProp `xml:"DAV: prop"`
	} `xml:"DAV: propstat"`
}

type davEntry struct {
	key        string
	collection bool
}

const davProperties = `<?xml version="1.0" encoding="utf-8"?><d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/><d:getcontentlength/></d:prop></d:propfind>`

func davSuccess(status string) bool {
	fields := strings.Fields(status)
	return len(fields) >= 2 && len(fields[1]) == 3 && fields[1][0] == '2'
}

func (c *webdavClient) list(ctx context.Context, key, depth string) ([]davEntry, error) {
	return c.properties(ctx, key, depth, true)
}

func (c *webdavClient) properties(ctx context.Context, key, depth string, collection bool) ([]davEntry, error) {
	u := c.objectURL(key, collection)
	resp, err := c.request(ctx, "PROPFIND", u, strings.NewReader(davProperties), int64(len(davProperties)), map[string]string{"Depth": depth, "Content-Type": "application/xml; charset=utf-8"})
	if err != nil {
		return nil, err
	}
	defer closeWebDAVResponse(resp)
	if resp.StatusCode != http.StatusMultiStatus {
		return nil, webdavStatus(resp.StatusCode)
	}
	const maxBytes = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || len(raw) > maxBytes {
		return nil, errors.New("WebDAV 目录响应过大或读取失败")
	}
	var multi struct {
		XMLName   xml.Name      `xml:"DAV: multistatus"`
		Responses []davResponse `xml:"DAV: response"`
	}
	if xml.Unmarshal(raw, &multi) != nil || len(multi.Responses) == 0 {
		return nil, errors.New("WebDAV 目录响应无效")
	}
	var entries []davEntry
	self, selfCollection := false, false
	for _, item := range multi.Responses {
		href, e := url.Parse(item.Href)
		if e != nil || href.User != nil || href.RawQuery != "" || href.ForceQuery || href.Fragment != "" {
			return nil, errors.New("WebDAV 返回了无效文件路径")
		}
		href = u.ResolveReference(href)
		if href.Scheme != c.base.Scheme || !strings.EqualFold(href.Host, c.base.Host) || href.Path != c.base.Path && !strings.HasPrefix(href.Path, c.base.Path+"/") {
			return nil, errors.New("WebDAV 返回了录像库以外的文件路径")
		}
		rel := ""
		if href.Path != c.base.Path {
			rel = strings.TrimSuffix(strings.TrimPrefix(href.Path, c.base.Path+"/"), "/")
		}
		parent := key
		if parent == "" {
			parent = "."
		}
		if rel != "" && !safeKey(rel) || rel != key && (depth == "0" || path.Dir(rel) != parent) {
			return nil, errors.New("WebDAV 目录层级或文件路径无效")
		}
		if item.Status != "" && !davSuccess(item.Status) {
			return nil, errors.New("WebDAV 目录资源不可访问")
		}
		var entry davEntry
		entry.key = rel
		valid := false
		for _, prop := range item.Propstat {
			if davSuccess(prop.Status) {
				valid = true
				entry.collection = entry.collection || prop.Prop.ResourceType.Collection != nil
				if prop.Prop.Length != "" {
					if n, e := strconv.ParseInt(strings.TrimSpace(prop.Prop.Length), 10, 64); e != nil || n < 0 {
						return nil, errors.New("WebDAV 文件大小无效")
					}
				}
			}
		}
		if !valid {
			return nil, errors.New("WebDAV 目录属性不可读取")
		}
		if rel == key {
			self, selfCollection = true, entry.collection
		}
		entries = append(entries, entry)
	}
	if !self || collection && !selfCollection {
		return nil, errors.New("WebDAV 目标不是可访问的目录")
	}
	return entries, nil
}

// MKCOL does not create intermediate collections. A 405 only means the name
// exists, so verify it is a collection rather than silently accepting a file.
func (c *webdavClient) ensureCollection(ctx context.Context, u *url.URL, key string) error {
	resp, err := c.request(ctx, "MKCOL", u, nil, 0, nil)
	if err != nil {
		return err
	}
	closeWebDAVResponse(resp)
	if resp.StatusCode == http.StatusCreated {
		return nil
	}
	if resp.StatusCode == http.StatusMethodNotAllowed {
		_, err = c.list(ctx, key, "0")
		return err
	}
	return webdavStatus(resp.StatusCode)
}

func (c *webdavClient) ensureRoot(ctx context.Context, l Library) error {
	u, _ := webdavEndpoint(l.Endpoint)
	// Prefix parents can be outside the final library; only create/check the
	// explicitly configured prefix chain, never enumerate or delete its parents.
	for _, part := range strings.Split(l.Prefix, "/") {
		u.Path += "/" + part
		probe := *c
		probe.base = u
		if err := probe.ensureCollection(ctx, probe.objectURL("", true), ""); err != nil {
			return err
		}
	}
	return nil
}

func (c *webdavClient) prepareWrite(ctx context.Context, l Library, key string) error {
	if err := c.ensureRoot(ctx, l); err != nil {
		return err
	}
	parent := ""
	if dir := path.Dir(key); dir != "." {
		for _, part := range strings.Split(dir, "/") {
			if parent != "" {
				parent += "/"
			}
			parent += part
			if err := c.ensureCollection(ctx, c.objectURL(parent, true), parent); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *webdavClient) write(ctx context.Context, l Library, key string, reader io.Reader, size int64) error {
	if size < 0 {
		return errors.New("WebDAV 文件大小无效")
	}
	if err := c.prepareWrite(ctx, l, key); err != nil {
		return err
	}
	tmp := key + ".writing-" + uid()
	// Cancellation must still remove a failed upload, within a short deadline.
	defer func() {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = c.remove(clean, tmp)
	}()
	limited := &io.LimitedReader{R: reader, N: size}
	resp, err := c.request(ctx, "PUT", c.objectURL(tmp, false), limited, size, map[string]string{"Content-Type": "application/octet-stream"})
	if err != nil {
		return err
	}
	closeWebDAVResponse(resp)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return webdavStatus(resp.StatusCode)
	}
	if limited.N != 0 {
		return io.ErrUnexpectedEOF
	}
	var extra [1]byte
	if n, err := reader.Read(extra[:]); n != 0 || err != io.EOF {
		return errors.New("WebDAV 上传文件大小不符")
	}
	if err = c.fileTarget(ctx, key); err != nil {
		return err
	}
	resp, err = c.request(ctx, "MOVE", c.objectURL(tmp, false), nil, 0, map[string]string{"Destination": c.objectURL(key, false).String(), "Overwrite": "T"})
	if err != nil {
		return err
	}
	closeWebDAVResponse(resp)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("WebDAV 改名失败：%w；若服务不支持改名，可切换兼容直写", webdavStatus(resp.StatusCode))
	}
	return nil
}

func (c *webdavClient) remove(ctx context.Context, key string) error {
	if err := c.fileTarget(ctx, key); err != nil {
		return err
	}
	resp, err := c.request(ctx, "DELETE", c.objectURL(key, false), nil, 0, nil)
	if err != nil {
		return err
	}
	closeWebDAVResponse(resp)
	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	return webdavStatus(resp.StatusCode)
}

// DELETE and an overwriting MOVE may recursively remove a collection. Storage
// operations own individual files only, never an entire remote directory.
func (c *webdavClient) fileTarget(ctx context.Context, key string) error {
	entries, err := c.properties(ctx, key, "0", false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.collection {
			return errors.New("禁止覆盖或删除 WebDAV 目录")
		}
	}
	return nil
}

func (c *webdavClient) manifests(ctx context.Context, visit func(string) error) error {
	queue := []string{""}
	seen := map[string]bool{"": true}
	for i := 0; i < len(queue); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := c.list(ctx, queue[i], "1")
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.key == queue[i] {
				continue
			}
			if entry.collection {
				if !seen[entry.key] {
					if len(seen) >= 100000 {
						return errors.New("WebDAV 目录过多，无法重建索引")
					}
					seen[entry.key] = true
					queue = append(queue, entry.key)
				}
			} else if strings.HasSuffix(entry.key, ".meta.json") {
				if err = visit(entry.key); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
