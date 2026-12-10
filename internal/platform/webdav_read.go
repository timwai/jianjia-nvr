package platform

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Read redirects are separate from DAV mutations. A signed download URL is
// kept only in memory; DAV passwords never follow it to another origin.
type davReadLink struct {
	url      *url.URL
	auth     bool
	resolved time.Time
}

func sameReadOrigin(a, b *url.URL) bool {
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if u.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}

var blockedReadNetworks = func() []netip.Prefix {
	var result []netip.Prefix
	for _, raw := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "64:ff9b::/96", "64:ff9b:1::/48", "2001::/32", "2001:db8::/32", "2002::/16"} {
		result = append(result, netip.MustParsePrefix(raw))
	}
	return result
}()

func publicReadIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip) {
		return false
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	for _, prefix := range blockedReadNetworks {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

var errDAVReadConnection = errors.New("WebDAV 下载连接暂时失败")
var errRetryableDAVRead = errors.New("WebDAV 下载内容暂时不可用")

var errPrivateReadRedirect = errors.New("拒绝下载链接访问私有网络，请使用 WebDAV 本机代理")

func dialPublicRead(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, errors.New("下载地址无效")
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, errors.New("下载地址解析失败")
	}
	// Reject mixed public/private DNS answers, and dial the checked IP itself.
	// Never use an environment proxy or resolve the name a second time.
	for _, ip := range ips {
		if !publicReadIP(ip) {
			return nil, errPrivateReadRedirect
		}
	}
	for _, ip := range ips {
		conn, e := (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if e == nil {
			return conn, nil
		}
	}
	return nil, errors.New("下载服务器连接失败")
}
func newDAVReadClient() *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: dialPublicRead, ResponseHeaderTimeout: 20 * time.Second, IdleConnTimeout: 60 * time.Second, TLSHandshakeTimeout: 10 * time.Second, MaxIdleConns: 16, MaxIdleConnsPerHost: 4, ForceAttemptHTTP2: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func (c *webdavClient) readRequest(ctx context.Context, method, key string, headers map[string]string, cached *davReadLink) (*http.Response, davReadLink, error) {
	if method != "GET" && method != "HEAD" {
		return nil, davReadLink{}, errors.New("此操作禁止跟随重定向")
	}
	origin := c.objectURL(key, false)
	initial := davReadLink{url: origin, auth: true, resolved: time.Now()}
	if cached != nil && cached.url != nil && time.Since(cached.resolved) < time.Minute {
		initial = *cached
	}
	for refresh := 0; refresh < 2; refresh++ {
		link := initial
		for hops := 0; hops <= 5; hops++ {
			u := link.url
			if u == nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
				return nil, link, errors.New("WebDAV 下载重定向地址无效")
			}
			if origin.Scheme == "https" && u.Scheme != "https" {
				return nil, link, errors.New("拒绝 WebDAV 下载链接降级为 HTTP")
			}
			own := sameReadOrigin(u, c.base)
			if !own {
				if ip, e := netip.ParseAddr(u.Hostname()); e == nil && !publicReadIP(ip) {
					return nil, link, errPrivateReadRedirect
				}
			}
			req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
			if err != nil {
				return nil, link, errors.New("WebDAV 下载请求无效")
			}
			req.Header.Set("Accept-Encoding", "identity")
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			client := c.readClient
			if own {
				client = c.client
				if link.auth {
					req.SetBasicAuth(c.username, c.password)
				}
			}
			resp, err := client.Do(req)
			if err != nil {
				if ctx.Err() != nil {
					return nil, link, ctx.Err()
				}
				if errors.Is(err, errPrivateReadRedirect) {
					return nil, link, errPrivateReadRedirect
				}
				return nil, link, errDAVReadConnection
			}
			// An expired cached signed URL is resolved through DAV once, never retried
			// indefinitely or persisted in job errors.
			if refresh == 0 && cached != nil && initial.url != origin && (resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404 || resp.StatusCode == 410) {
				closeWebDAVResponse(resp)
				break
			}
			switch resp.StatusCode {
			case 301, 302, 303, 307, 308:
				location, err := resp.Location()
				closeWebDAVResponse(resp)
				if err != nil {
					return nil, link, errors.New("WebDAV 下载重定向地址无效")
				}
				if u.Scheme == "https" && location.Scheme != "https" {
					return nil, link, errors.New("拒绝 WebDAV 下载链接降级为 HTTP")
				}
				link = davReadLink{url: location, auth: link.auth && sameReadOrigin(location, c.base) && path.Clean(location.Path) == location.Path && !strings.ContainsAny(location.Path, "\\\x00") && (location.Path == c.base.Path || strings.HasPrefix(location.Path, c.base.Path+"/")), resolved: time.Now()}
			default:
				return resp, link, nil
			}
			if hops == 5 {
				return nil, link, errors.New("WebDAV 下载重定向次数过多")
			}
		}
		initial = davReadLink{url: origin, auth: true, resolved: time.Now()}
		cached = nil
	}
	return nil, initial, errors.New("WebDAV 下载链接不可用")
}

var errRangeUnsupported = errors.New("存储服务不支持按需读取")

type davRangeFile struct {
	client *webdavClient
	ctx    context.Context
	key    string
	size   int64
	etag   string
	link   davReadLink
	mu     sync.Mutex
}

func (c *webdavClient) rangeFile(ctx context.Context, key string, size int64) (*davRangeFile, error) {
	f := &davRangeFile{client: c, ctx: ctx, key: key, size: size}
	// Probe the actual GET behavior: some services advertise ranges but return
	// the entire file. Close that response immediately and use the legacy cache.
	var first [1]byte
	if _, err := f.ReadAt(first[:], 0); err != nil {
		return nil, err
	}
	return f, nil
}
func (f *davRangeFile) Close() error { return nil }
func (f *davRangeFile) ReadAt(p []byte, off int64) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for attempt := 0; ; attempt++ {
		n, err := f.readAt(p, off)
		if err == nil || off >= 0 && off < f.size && int64(n) == min(int64(len(p)), f.size-off) {
			return n, err
		}
		if f.ctx.Err() != nil {
			return n, f.ctx.Err()
		}
		if attempt >= 2 || (!errors.Is(err, errDAVReadConnection) && !errors.Is(err, errRetryableDAVRead)) {
			return n, err
		}
		timer := time.NewTimer(time.Duration(attempt+1) * 500 * time.Millisecond)
		select {
		case <-f.ctx.Done():
			timer.Stop()
			return n, f.ctx.Err()
		case <-timer.C:
		}
	}
}
func (f *davRangeFile) readAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("录像读取位置无效")
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off >= f.size {
		return 0, io.EOF
	}
	end := off + min(f.size-off, int64(len(p))) - 1
	headers := map[string]string{"Range": "bytes=" + strconv.FormatInt(off, 10) + "-" + strconv.FormatInt(end, 10)}
	if f.etag != "" && !strings.HasPrefix(f.etag, "W/") {
		headers["If-Match"] = f.etag
	}
	resp, link, err := f.client.readRequest(f.ctx, "GET", f.key, headers, &f.link)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	f.link = link
	if resp.StatusCode == 200 {
		return 0, errRangeUnsupported
	}
	if resp.StatusCode == 429 || resp.StatusCode >= 500 && resp.StatusCode <= 599 {
		return 0, errRetryableDAVRead
	}
	if resp.StatusCode != 206 {
		return 0, webdavStatus(resp.StatusCode)
	}
	expected := "bytes " + strconv.FormatInt(off, 10) + "-" + strconv.FormatInt(end, 10) + "/" + strconv.FormatInt(f.size, 10)
	if resp.Header.Get("Content-Range") != expected || resp.ContentLength >= 0 && resp.ContentLength != end-off+1 {
		return 0, errors.New("远端录像范围或文件大小发生变化")
	}
	etag := resp.Header.Get("ETag")
	if f.etag != "" && etag != f.etag {
		return 0, errors.New("远端录像已变化，请重新扫描录像库")
	}
	if f.etag == "" {
		f.etag = etag
	}
	n, err := io.ReadFull(resp.Body, p[:int(end-off+1)])
	if err != nil {
		if f.ctx.Err() != nil {
			return n, f.ctx.Err()
		}
		return n, errRetryableDAVRead
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}
