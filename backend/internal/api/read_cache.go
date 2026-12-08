package api

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// ReadCache is a process-local, tenant-scoped JSON microcache. Install Middleware
// AFTER authentication and BEFORE RLS so hits skip database transactions and
// writes invalidate only after the transaction has finished. Background workers
// and other API processes are not coordinated: their changes become visible at
// TTL expiry. Do not use this cache across multiple API replicas without a shared
// invalidation mechanism.
type ReadCache struct {
	mu               sync.Mutex
	entries          map[readCacheKey]*list.Element
	lru              *list.List
	flights          map[readFlightKey]chan struct{}
	users            map[int]*readCacheUser
	bytes            int
	maxItems         int
	maxBytes         int
	ttl              time.Duration
	now              func() time.Time
	globalGeneration uint64
	globalWrites     int
}

type readCacheKey struct {
	userID int
	uri    string
	admin  bool
}
type readFlightKey struct {
	readCacheKey
	generation       uint64
	globalGeneration uint64
}
type readCacheUser struct {
	refs, writes int
	generation   uint64
}
type readCacheEntry struct {
	key     readCacheKey
	body    []byte
	etag    string
	expires time.Time
}

const maxReadCacheBody = 1 << 20

func NewReadCache() *ReadCache {
	return &ReadCache{
		entries: make(map[readCacheKey]*list.Element), lru: list.New(),
		flights: make(map[readFlightKey]chan struct{}), users: make(map[int]*readCacheUser),
		maxItems: 1024, maxBytes: 32 << 20, ttl: 10 * time.Second, now: time.Now,
	}
}

func cachedReadRoute(route string) bool {
	switch route {
	case "/api/feeds", "/api/articles/unread-count", "/api/articles/:id", "/api/stats", "/api/stats/progress":
		return true
	}
	return false
}

func (m *ReadCache) acquireUser(uid int) *readCacheUser {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.users[uid]
	if u == nil {
		u = &readCacheUser{}
		m.users[uid] = u
	}
	u.refs++
	return u
}

func (m *ReadCache) releaseUser(uid int, u *readCacheUser) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u.refs--
	if u.refs == 0 {
		delete(m.users, uid)
	}
}

func (m *ReadCache) remove(e *list.Element) {
	entry := e.Value.(*readCacheEntry)
	delete(m.entries, entry.key)
	m.bytes -= len(entry.body) + len(entry.key.uri)
	m.lru.Remove(e)
}

// invalidate is called under mu. Generation fencing prevents an older in-flight
// read from repopulating entries after a write, even if it finishes much later.
func (m *ReadCache) invalidate(uid int, u *readCacheUser) {
	u.generation++
	for key, e := range m.entries {
		if key.userID == uid {
			m.remove(e)
		}
	}
}

func (m *ReadCache) beginWrite(uid int) func() {
	u := m.acquireUser(uid)
	m.mu.Lock()
	u.writes++
	m.invalidate(uid, u)
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		u.writes--
		m.invalidate(uid, u)
		m.mu.Unlock()
		m.releaseUser(uid, u)
	}
}

// Global writes affect owners other than the authenticated caller. Fence both
// in-flight loads and their singleflight keys, without discarding live flights
// (their leaders still own closing the wait channels).
func (m *ReadCache) invalidateGlobal() {
	m.globalGeneration++
	clear(m.entries)
	m.lru.Init()
	m.bytes = 0
}

func (m *ReadCache) beginGlobalWrite() func() {
	m.mu.Lock()
	m.globalWrites++
	m.invalidateGlobal()
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.globalWrites--
		m.invalidateGlobal()
	}
}

func globalCacheWrite(c *gin.Context) bool {
	if c.Request.Method != http.MethodPost || !c.GetBool("isAdmin") {
		return false
	}
	switch c.FullPath() {
	case "/api/admin/backups/restore", "/api/admin/backups/restore-upload":
		return true
	}
	return false
}

func (m *ReadCache) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		uid := c.GetInt("userID")
		if uid <= 0 {
			c.Next()
			return
		}
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead:
		case http.MethodOptions:
			c.Next()
			return
		default:
			if globalCacheWrite(c) {
				defer m.beginGlobalWrite()()
			} else {
				defer m.beginWrite(uid)()
			}
			c.Next()
			return
		}
		// Gin currently registers GET only. Do not turn unregistered HEAD routes
		// into successful reads; FullPath is the explicit cache allowlist.
		if !cachedReadRoute(c.FullPath()) || c.GetHeader("Range") != "" {
			c.Next()
			return
		}
		// ParseQuery errors must not collapse malformed queries into valid keys.
		query, err := url.ParseQuery(c.Request.URL.RawQuery)
		if err != nil {
			c.Next()
			return
		}
		key := readCacheKey{uid, c.Request.URL.EscapedPath() + "?" + query.Encode(), c.GetBool("isAdmin")}
		if len(key.uri) > 8192 {
			c.Next()
			return
		}
		u := m.acquireUser(uid)
		defer m.releaseUser(uid, u)
		for {
			m.mu.Lock()
			if u.writes > 0 || m.globalWrites > 0 {
				m.mu.Unlock()
				c.Next()
				return
			}
			if e := m.entries[key]; e != nil {
				entry := e.Value.(*readCacheEntry)
				if m.now().Before(entry.expires) {
					m.lru.MoveToFront(e)
					m.mu.Unlock()
					serveCachedRead(c, entry)
					c.Abort()
					return
				}
				m.remove(e)
			}
			flightKey := readFlightKey{key, u.generation, m.globalGeneration}
			if done := m.flights[flightKey]; done != nil {
				m.mu.Unlock()
				select {
				case <-done:
					continue
				case <-c.Request.Context().Done():
					c.AbortWithStatus(http.StatusRequestTimeout)
					return
				}
			}
			// Bound bookkeeping for concurrent distinct misses as well as entries.
			if len(m.flights) >= m.maxItems {
				m.mu.Unlock()
				c.Next()
				return
			}
			done := make(chan struct{})
			m.flights[flightKey] = done
			m.mu.Unlock()
			func() {
				defer func() {
					m.mu.Lock()
					delete(m.flights, flightKey)
					close(done)
					m.mu.Unlock()
				}()
				m.fill(c, key, u, flightKey.generation, flightKey.globalGeneration)
			}()
			return
		}
	}
}

func (m *ReadCache) fill(c *gin.Context, key readCacheKey, u *readCacheUser, generation, globalGeneration uint64) {
	writer := &readCacheWriter{ResponseWriter: c.Writer, status: http.StatusOK}
	original := c.Writer
	c.Writer = writer
	defer func() { c.Writer = original }()
	// Preserve handler-owned validators, including for oversized responses that
	// bypass this cache. A handler's 304 is forwarded without retaining a body.
	c.Next()
	c.Writer = original
	if writer.passthrough {
		return
	}
	if writer.status != http.StatusOK || len(c.Errors) > 0 || c.GetHeader("Accept") == "text/event-stream" ||
		!strings.HasPrefix(original.Header().Get("Content-Type"), "application/json") ||
		len(original.Header().Values("Set-Cookie")) > 0 {
		writer.flush()
		return
	}
	body := bytes.Clone(writer.body.Bytes())
	// A weak validator describes JSON content across gzip/identity encodings.
	entry := &readCacheEntry{key: key, body: body, etag: fmt.Sprintf(`W/"%x"`, sha256.Sum256(append([]byte(strconv.Itoa(key.userID)+":"+key.uri+":"), body...)))}
	m.mu.Lock()
	size := len(body) + len(key.uri)
	if u.writes == 0 && u.generation == generation && m.globalWrites == 0 &&
		m.globalGeneration == globalGeneration && c.Request.Context().Err() == nil && size <= m.maxBytes {
		entry.expires = m.now().Add(m.ttl)
		for len(m.entries) >= m.maxItems || m.bytes+size > m.maxBytes {
			m.remove(m.lru.Back())
		}
		m.entries[key] = m.lru.PushFront(entry)
		m.bytes += size
	}
	m.mu.Unlock()
	serveCachedRead(c, entry)
}

func serveCachedRead(c *gin.Context, entry *readCacheEntry) {
	c.Header("Cache-Control", "private, no-cache")
	c.Header("ETag", entry.etag)
	for _, tag := range strings.Split(c.GetHeader("If-None-Match"), ",") {
		tag = strings.TrimSpace(tag)
		if tag == "*" || strings.TrimPrefix(tag, "W/") == strings.TrimPrefix(entry.etag, "W/") {
			c.Header("Content-Length", "")
			c.Status(http.StatusNotModified)
			return
		}
	}
	if c.Request.Method == http.MethodHead {
		c.Header("Content-Type", "application/json; charset=utf-8")
		c.Header("Content-Length", strconv.Itoa(len(entry.body)))
		c.Status(http.StatusOK)
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", entry.body)
}

// Only allowlisted finite JSON handlers use this writer. Large responses spill
// directly to the client instead of growing the cache or an unbounded buffer.
type readCacheWriter struct {
	gin.ResponseWriter
	body        bytes.Buffer
	status      int
	written     bool
	passthrough bool
}

func (w *readCacheWriter) WriteHeader(status int) {
	if !w.written {
		w.status = status
	}
}
func (w *readCacheWriter) WriteHeaderNow() { w.written = true }
func (w *readCacheWriter) Status() int     { return w.status }
func (w *readCacheWriter) Written() bool   { return w.written }
func (w *readCacheWriter) Size() int {
	if w.passthrough {
		return w.ResponseWriter.Size()
	}
	if !w.written {
		return -1
	}
	return w.body.Len()
}
func (w *readCacheWriter) Write(data []byte) (int, error) {
	w.written = true
	if !w.passthrough && w.body.Len()+len(data) > maxReadCacheBody {
		w.flush()
	}
	if w.passthrough {
		return w.ResponseWriter.Write(data)
	}
	return w.body.Write(data)
}
func (w *readCacheWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }
func (w *readCacheWriter) Flush()                            { w.flush(); w.ResponseWriter.Flush() }
func (w *readCacheWriter) flush() {
	if w.passthrough {
		return
	}
	w.passthrough = true
	w.ResponseWriter.WriteHeader(w.status)
	w.ResponseWriter.WriteHeaderNow()
	_, _ = w.ResponseWriter.Write(w.body.Bytes())
	w.body.Reset()
}
