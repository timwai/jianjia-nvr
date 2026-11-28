package xiaomi

import (
	"context"
	camera "github.com/AlexxIT/go2rtc/pkg/xiaomi"
	"time"
)

var configuredAccountIDs = map[string]bool{}

func IsConfiguredAccount(id string) bool {
	cloudsMu.Lock()
	defer cloudsMu.Unlock()
	return configuredAccountIDs[id]
}

// AccountIDs exposes references only, never authorization tokens.
func AccountIDs() []string {
	cloudsMu.Lock()
	defer cloudsMu.Unlock()
	ids := []string{}
	for id := range tokens {
		ids = append(ids, id)
	}
	return ids
}

func RegisterAccount(id, token string) {
	cloudsMu.Lock()
	defer cloudsMu.Unlock()
	if tokens == nil {
		tokens = map[string]string{}
	}
	tokens[id] = token
	delete(clouds, id)
}
func RemoveAccount(id string) {
	cloudsMu.Lock()
	defer cloudsMu.Unlock()
	delete(tokens, id)
	delete(clouds, id)
}
func AccountDevices(id, region string) ([]camera.CloudDevice, error) {
	c, e := getCloud(id)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return camera.DiscoverDevices(c.WithContext(ctx), GetBaseURL(region), "")
}
