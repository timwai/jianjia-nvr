package platform

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type readRoundTripper func(*http.Request) (*http.Response, error)

func (f readRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func readResponse(r *http.Request, status int, headers http.Header, raw string) *http.Response {
	return &http.Response{Request: r, StatusCode: status, Header: headers, ContentLength: int64(len(raw)), Body: io.NopCloser(strings.NewReader(raw))}
}
func TestDAVReadRedirectStripsSecretsAndRefreshesSignedURL(t *testing.T) {
	s := testServer(t)
	var originRequests, downloadRequests atomic.Int32
	var expired atomic.Bool
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "dav-user" || password != "test-only-dav-password" {
			w.WriteHeader(401)
			return
		}
		originRequests.Add(1)
		token := "first"
		if expired.Load() {
			token = "second"
		}
		http.Redirect(w, r, "https://cdn.example.test/video?sign="+token, 302)
	}))
	defer remote.Close()
	l := addDAV(t, s, remote.URL)
	c, _ := s.webdav(l)
	c.readClient.Transport = readRoundTripper(func(r *http.Request) (*http.Response, error) {
		downloadRequests.Add(1)
		for _, header := range []string{"Authorization", "Cookie", "Referer", "Proxy-Authorization"} {
			if r.Header.Get(header) != "" {
				t.Errorf("secret header forwarded: %s", header)
			}
		}
		if expired.Load() && r.URL.Query().Get("sign") == "first" {
			return readResponse(r, 403, http.Header{}, ""), nil
		}
		if r.Header.Get("Range") == "" {
			return readResponse(r, 200, http.Header{}, "0123456789"), nil
		}
		var a, b int64
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &a, &b); err != nil {
			t.Error(err)
		}
		h := http.Header{"Content-Range": {fmt.Sprintf("bytes %d-%d/10", a, b)}, "Etag": {`"version-1"`}}
		return readResponse(r, 206, h, "0123456789"[a:b+1]), nil
	})
	reader, err := c.read(s.ctx, "clip")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(reader)
	reader.Close()
	if string(raw) != "0123456789" {
		t.Fatal("redirect body not read")
	}
	f, err := c.rangeFile(s.ctx, "clip", 10)
	if err != nil {
		t.Fatal(err)
	}
	expired.Store(true)
	p := make([]byte, 3)
	if n, err := f.ReadAt(p, 5); err != nil || n != 3 || string(p) != "567" {
		t.Fatal("expired URL not refreshed", err)
	}
	before := originRequests.Load()
	if _, err = f.ReadAt(p, 7); err != nil {
		t.Fatal(err)
	}
	if originRequests.Load() != before {
		t.Fatal("fresh signed URL not reused")
	}
	if downloadRequests.Load() < 4 {
		t.Fatal("redirect target unused")
	}
}
func TestDAVReadRedirectBoundariesAndMutations(t *testing.T) {
	for _, target := range []string{"http://169.254.169.254/latest/meta-data", "http://127.0.0.1:1234/secret", "https://192.168.31.14:5001/", "https://[::1]/", "https://user:pass@example.test/", "file:///etc/passwd", "https://example.test/file#fragment"} {
		t.Run(target, func(t *testing.T) {
			s := testServer(t)
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Location", target); w.WriteHeader(302) }))
			defer remote.Close()
			l := addDAV(t, s, remote.URL)
			c, _ := s.webdav(l)
			c.readClient.Transport = readRoundTripper(func(r *http.Request) (*http.Response, error) {
				t.Error("unsafe target reached")
				return readResponse(r, 200, http.Header{}, "x"), nil
			})
			if _, err := c.read(s.ctx, "clip"); err == nil {
				t.Fatal("unsafe redirect followed")
			}
			resp, err := c.request(s.ctx, "DELETE", c.objectURL("clip", false), nil, 0, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != 302 {
				t.Fatal("mutation followed redirect")
			}
		})
	}
	s := testServer(t)
	var outsideAuth atomic.Bool
	var remote *httptest.Server
	remote = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/public" {
			outsideAuth.Store(r.Header.Get("Authorization") != "")
			_, _ = io.WriteString(w, "public")
			return
		}
		http.Redirect(w, r, remote.URL+"/public", 302)
	}))
	defer remote.Close()
	l := addDAV(t, s, remote.URL)
	c, _ := s.webdav(l)
	f, err := c.read(s.ctx, "clip")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if outsideAuth.Load() {
		t.Fatal("credentials left library prefix")
	}
	c.readClient.Transport = readRoundTripper(func(r *http.Request) (*http.Response, error) {
		return readResponse(r, 302, http.Header{"Location": {"http://example.test/downgrade"}}, ""), nil
	})
	link := davReadLink{url: mustReadURL(t, "https://example.test/start"), resolved: time.Now()}
	if _, _, err = c.readRequest(s.ctx, "GET", "clip", nil, &link); err == nil {
		t.Fatal("TLS downgrade followed")
	}
	for _, raw := range []string{"127.0.0.1", "10.0.0.1", "172.16.1.1", "192.168.0.1", "100.100.100.200", "169.254.169.254", "::1", "fc00::1", "::ffff:127.0.0.1", "64:ff9b::7f00:1", "2002:7f00:1::"} {
		if publicReadIP(netip.MustParseAddr(raw)) {
			t.Fatal("private/reserved IP allowed", raw)
		}
	}
	if conn, err := dialPublicRead(s.ctx, "tcp", "127.0.0.1:9"); err == nil {
		conn.Close()
		t.Fatal("private DNS result allowed")
	}
}
func mustReadURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
func TestDAVRangesRejectIgnoredInvalidAndChangedResponses(t *testing.T) {
	for _, kind := range []string{"ignored", "bad-range", "short", "changed", "loop"} {
		t.Run(kind, func(t *testing.T) {
			s := testServer(t)
			var requests atomic.Int32
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := requests.Add(1)
				switch kind {
				case "ignored":
					_, _ = io.WriteString(w, "0123456789")
					return
				case "loop":
					http.Redirect(w, r, r.URL.String(), 302)
					return
				}
				var a, b int64
				_, _ = fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &a, &b)
				if kind == "bad-range" {
					a++
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/10", a, b))
				etag := `"v1"`
				if kind == "changed" && n > 1 {
					etag = `"v2"`
				}
				w.Header().Set("ETag", etag)
				w.Header().Set("Content-Length", strconv.FormatInt(b-a+1, 10))
				w.WriteHeader(206)
				if kind != "short" {
					_, _ = w.Write(bytes.Repeat([]byte("x"), int(max(0, b-a+1))))
				}
			}))
			defer remote.Close()
			l := addDAV(t, s, remote.URL)
			c, _ := s.webdav(l)
			f, err := c.rangeFile(context.Background(), "clip", 10)
			if kind == "changed" {
				if err != nil {
					t.Fatal(err)
				}
				_, err = f.ReadAt(make([]byte, 2), 1)
			}
			if err == nil {
				t.Fatal("bad response accepted", kind)
			}
		})
	}
}

func TestDAVRangeRetriesTransientFailuresWithoutChangingBytes(t *testing.T) {
	for _, failure := range []string{"503", "429", "truncated", "connection"} {
		t.Run(failure, func(t *testing.T) {
			s := testServer(t)
			endpoint, _ := davFixture(t, nil)
			l := addDAV(t, s, endpoint)
			c, _ := s.webdav(l)
			var requests atomic.Int32
			c.client.Transport = readRoundTripper(func(r *http.Request) (*http.Response, error) {
				count := requests.Add(1)
				var a, b int64
				_, _ = fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &a, &b)
				header := http.Header{"Content-Range": {fmt.Sprintf("bytes %d-%d/10", a, b)}, "Etag": {`"v1"`}}
				if count == 2 {
					switch failure {
					case "503":
						return readResponse(r, 503, http.Header{}, ""), nil
					case "429":
						return readResponse(r, 429, http.Header{}, ""), nil
					case "truncated":
						response := readResponse(r, 206, header, "")
						response.ContentLength = b - a + 1
						return response, nil
					case "connection":
						return nil, io.ErrUnexpectedEOF
					}
				}
				return readResponse(r, 206, header, "0123456789"[a:b+1]), nil
			})
			f, err := c.rangeFile(s.ctx, "clip", 10)
			if err != nil {
				t.Fatal(err)
			}
			p := make([]byte, 4)
			if n, err := f.ReadAt(p, 3); err != nil || n != 4 || string(p) != "3456" {
				t.Fatal("transient read not recovered", err, string(p))
			}
			if requests.Load() != 3 {
				t.Fatal("unexpected request count", requests.Load())
			}
		})
	}
}
func TestDAVRangeRetryBoundAndCancellation(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelled), func(t *testing.T) {
			s := testServer(t)
			endpoint, _ := davFixture(t, nil)
			l := addDAV(t, s, endpoint)
			c, _ := s.webdav(l)
			ctx, cancel := context.WithCancel(s.ctx)
			defer cancel()
			var count atomic.Int32
			c.client.Transport = readRoundTripper(func(r *http.Request) (*http.Response, error) {
				count.Add(1)
				if cancelled {
					cancel()
				}
				return readResponse(r, 503, http.Header{}, ""), nil
			})
			_, err := c.rangeFile(ctx, "clip", 10)
			if err == nil {
				t.Fatal("persistent failure accepted")
			}
			if cancelled {
				if !errors.Is(err, context.Canceled) || count.Load() != 1 {
					t.Fatal("cancelled retry continued", count.Load(), err)
				}
			} else if count.Load() != 3 {
				t.Fatal("unbounded retry", count.Load())
			}
		})
	}
}
