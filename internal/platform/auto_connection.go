package platform

import (
	"context"
	"sort"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
)

func (s *Server) channelSnapshot(ctx context.Context, id string) (Channel, bool) {
	for !s.controlMu.TryRLock() {
		select {
		case <-ctx.Done():
			return Channel{}, false
		case <-time.After(10 * time.Millisecond):
		}
	}
	defer s.controlMu.RUnlock()
	return s.channel(id)
}

// Reuse a connected route first, then LAN before relay. Aliases for the same
// camera endpoint must not turn a failed LAN attempt into several long retries.
func connectionOrder(c Channel) []string {
	names := append([]string(nil), c.Alternatives...)
	sort.SliceStable(names, func(i, j int) bool {
		rank := func(name string) int {
			if stream := streams.Get(name); stream != nil && len(stream.ActiveProducers()) > 0 {
				return 0
			}
			if c.Routes[name] == "lan" {
				return 1
			}
			return 2
		}
		return rank(names[i]) < rank(names[j])
	})
	seen := map[string]bool{}
	out := []string{}
	for _, name := range names {
		key := connectionIdentity(c, name)
		if !seen[key] {
			seen[key] = true
			out = append(out, name)
		}
	}
	return out
}

func connectionIdentity(c Channel, name string) string {
	for _, src := range c.Sources {
		if src.Name == name {
			return src.Host + ":" + src.Channel + ":" + src.Transport + ":" + src.Quality
		}
	}
	return name
}

func nextConnection(c Channel, failed map[string]time.Time) string {
	names := connectionOrder(c)
	sort.SliceStable(names, func(i, j int) bool {
		return failed[connectionIdentity(c, names[i])].Before(failed[connectionIdentity(c, names[j])])
	})
	if len(names) == 0 {
		return c.Stream
	}
	return names[0]
}
