package xiaomi

import (
	"context"
	"net/http"
)

type contextTransport struct {
	context context.Context
	base    http.RoundTripper
}

func (t contextTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return t.base.RoundTrip(r.Clone(t.context))
}

// WithContext scopes a multi-request discovery operation without changing the
// shared cloud client's timeout, cookies or authentication state.
func (c *Cloud) WithContext(ctx context.Context) *Cloud {
	clone := *c
	client := *c.client
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	client.Transport = contextTransport{ctx, base}
	clone.client = &client
	return &clone
}
