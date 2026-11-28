package xiaomi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestScopedCloudContextDoesNotMutateSharedClient(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer server.Close()
	c := NewCloud("test")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	clone := c.WithContext(ctx)
	if clone.client == c.client || clone.client.Jar != c.client.Jar {
		t.Fatal("client not independently scoped")
	}
	if _, e := clone.client.Get(server.URL); !errors.Is(e, context.Canceled) {
		t.Fatal("context cancellation ignored", e)
	}
	res, e := c.client.Get(server.URL)
	if e != nil {
		t.Fatal("shared client changed", e)
	}
	res.Body.Close()
}
