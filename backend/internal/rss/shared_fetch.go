package rss

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

// SharedURLKey normalizes identity without stripping possible credentials.
// Absence of credentials is NOT proof of publicity: callers must also require
// membership in the administrator-published public feed catalog.
func SharedURLKey(raw string) string {
	u, err := url.Parse(CanonicalFeedURL(strings.TrimSpace(raw)))
	if err != nil || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Opaque != "" || u.Hostname() == "" {
		return ""
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}
	u.Fragment, u.RawFragment = "", ""
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String()
}

const sharedFetchTTL = 2 * time.Minute
const sharedFetchMaxBytes = 32 << 20

type sharedFetchEntry struct {
	done    chan struct{}
	data    []byte
	err     error
	expires time.Time
}
type sharedFetchCache struct {
	mu      sync.Mutex
	entries map[string]*sharedFetchEntry
	bytes   int
}

// FetchShared is only for scheduled, explicitly public sources. Fetch remains
// uncached for manual refresh. Shared requests intentionally omit subscriber
// validators: a 304 for an old subscriber cannot populate a new subscriber.
// JSON snapshots give each subscriber its own parsed items (no mutable aliases).
func (f *Fetcher) FetchShared(ctx context.Context, raw, etag, modified string) (*FetchResult, error) {
	key := SharedURLKey(raw)
	if key == "" || f.shared == nil {
		return f.Fetch(ctx, raw, etag, modified)
	}
	c := f.shared
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string]*sharedFetchEntry)
	}
	for k, e := range c.entries {
		if !e.expires.IsZero() && time.Now().After(e.expires) {
			c.bytes -= len(e.data)
			delete(c.entries, k)
		}
	}
	e := c.entries[key]
	leader := e == nil
	if leader {
		e = &sharedFetchEntry{done: make(chan struct{})}
		c.entries[key] = e
	}
	c.mu.Unlock()
	if leader {
		result, err := f.Fetch(ctx, key, "", "")
		var data []byte
		if err == nil && result != nil {
			data, err = json.Marshal(result)
		}
		c.mu.Lock()
		e.data, e.err, e.expires = data, err, time.Now().Add(sharedFetchTTL)
		// Bound retained memory; in-flight entries are never evicted.
		for k, old := range c.entries {
			if c.bytes+len(data) <= sharedFetchMaxBytes {
				break
			}
			if old != e && !old.expires.IsZero() {
				c.bytes -= len(old.data)
				delete(c.entries, k)
			}
		}
		if err != nil || len(data) == 0 || len(data) > sharedFetchMaxBytes {
			delete(c.entries, key)
		} else {
			c.bytes += len(data)
		}
		close(e.done)
		c.mu.Unlock()
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-e.done:
	}
	if e.err != nil {
		return nil, e.err
	}
	if len(e.data) == 0 {
		return nil, nil
	}
	var result FetchResult
	if err := json.Unmarshal(e.data, &result); err != nil {
		return nil, err
	}
	return &result, nil
}
