package api

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func cacheRouter(cache *ReadCache) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(ResponseCompression())
	r.Use(func(c *gin.Context) {
		uid, _ := strconv.Atoi(c.GetHeader("X-Test-User"))
		if uid == 0 {
			c.AbortWithStatus(401)
			return
		}
		c.Set("userID", uid)
		c.Set("isAdmin", c.GetHeader("X-Test-Admin") == "true")
		c.Header("X-New-Token", c.GetHeader("X-Test-Token"))
		c.Next()
	})
	r.Use(cache.Middleware())
	return r
}

func cacheRequest(r http.Handler, method, path string, uid int, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("X-Test-User", strconv.Itoa(uid))
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestReadCacheHitsValidatorsAndTenantKeys(t *testing.T) {
	m := NewReadCache()
	r := cacheRouter(m)
	var calls atomic.Int32
	h := func(c *gin.Context) {
		calls.Add(1)
		c.JSON(200, gin.H{"user": c.GetInt("userID"), "uri": c.Request.URL.Path, "filter": c.Query("filter")})
	}
	for _, route := range []string{"/api/feeds", "/api/articles/unread-count", "/api/articles/:id", "/api/stats", "/api/stats/progress"} {
		r.GET(route, h)
	}
	for _, path := range []string{"/api/feeds", "/api/articles/unread-count", "/api/articles/1", "/api/stats", "/api/stats/progress"} {
		t.Run(path, func(t *testing.T) {
			before := calls.Load()
			first := cacheRequest(r, "GET", path+"?z=1&filter=a", 1, "X-Test-Token", "old-token")
			etag := first.Header().Get("ETag")
			if first.Code != 200 || etag == "" || first.Header().Get("Cache-Control") != "private, no-cache" {
				t.Fatal(first)
			}
			hit := cacheRequest(r, "GET", path+"?filter=a&z=1", 1, "X-Test-Token", "fresh-token")
			if calls.Load() != before+1 || hit.Body.String() != first.Body.String() || hit.Header().Get("X-New-Token") != "fresh-token" {
				t.Fatal("hit did not skip handler or replayed a token")
			}
			for _, validator := range []string{etag, strings.TrimPrefix(etag, "W/"), `"different", ` + etag, "*"} {
				w := cacheRequest(r, "GET", path+"?z=1&filter=a", 1, "If-None-Match", validator)
				if w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("ETag") != etag {
					t.Fatalf("validator %s: %d %s", validator, w.Code, w.Body.String())
				}
			}
			if calls.Load() != before+1 {
				t.Fatal("304 queried handler")
			}
			other := cacheRequest(r, "GET", path+"?z=1&filter=a", 2, "If-None-Match", etag)
			if other.Code != 200 || !strings.Contains(other.Body.String(), `"user":2`) {
				t.Fatal("cross-tenant leak")
			}
			cacheRequest(r, "GET", path+"?z=1&filter=b", 1)
			cacheRequest(r, "GET", path+"?z=1&filter=a", 1, "X-Test-Admin", "true")
			if calls.Load() != before+4 {
				t.Fatal("query or privilege keys collided")
			}
		})
	}
	if w := cacheRequest(r, "GET", "/api/feeds", 0); w.Code != 401 {
		t.Fatal("cache bypassed authentication")
	}
	if len(m.users) != 0 || len(m.flights) != 0 {
		t.Fatal("request bookkeeping leaked")
	}
}

func waitCacheCondition(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !fn() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for concurrent requests")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestReadCacheSingleflight(t *testing.T) {
	m := NewReadCache()
	r := cacheRouter(m)
	var calls atomic.Int32
	gate := make(chan struct{})
	r.GET("/api/feeds", func(c *gin.Context) { calls.Add(1); <-gate; c.JSON(200, gin.H{"feeds": 1}) })
	const count = 24
	var wg sync.WaitGroup
	results := make(chan *httptest.ResponseRecorder, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); results <- cacheRequest(r, "GET", "/api/feeds", 1) }()
	}
	waitCacheCondition(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.users[1] != nil && m.users[1].refs == count })
	close(gate)
	wg.Wait()
	close(results)
	for w := range results {
		if w.Code != 200 || w.Body.String() != `{"feeds":1}` {
			t.Fatal(w)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("singleflight performed %d loads", calls.Load())
	}
}

func TestReadCacheWriteInvalidationAndLateFillFence(t *testing.T) {
	m := NewReadCache()
	r := cacheRouter(m)
	var value atomic.Int32
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	r.GET("/api/feeds", func(c *gin.Context) {
		calls.Add(1)
		v := value.Load()
		if c.Query("slow") == "1" && v == 0 {
			close(started)
			<-release
		}
		c.JSON(200, gin.H{"value": v})
	})
	r.POST("/api/feeds", func(c *gin.Context) { value.Add(1); c.Status(204) })
	first := cacheRequest(r, "GET", "/api/feeds", 1)
	cacheRequest(r, "GET", "/api/feeds", 2)
	done := make(chan struct{})
	go func() { defer close(done); cacheRequest(r, "GET", "/api/feeds?slow=1", 1) }()
	<-started
	cacheRequest(r, "POST", "/api/feeds", 1)
	close(release)
	<-done
	w := cacheRequest(r, "GET", "/api/feeds", 1, "If-None-Match", first.Header().Get("ETag"))
	if w.Code != 200 || w.Body.String() != `{"value":1}` {
		t.Fatal("write did not invalidate", w.Body.String())
	}
	w = cacheRequest(r, "GET", "/api/feeds?slow=1", 1)
	if w.Body.String() != `{"value":1}` {
		t.Fatal("late fill resurrected stale data")
	}
	before := calls.Load()
	cacheRequest(r, "GET", "/api/feeds", 2)
	if calls.Load() != before {
		t.Fatal("invalidated another tenant")
	}
}

func TestReadCacheWriteFenceCoversCommitAndConcurrentReaders(t *testing.T) {
	m := NewReadCache()
	r := cacheRouter(m)
	var committed atomic.Int32
	var calls atomic.Int32
	commitStarted, commitAllowed := make(chan struct{}), make(chan struct{})
	// Models RLS: commit takes place AFTER the mutation handler returns.
	r.Use(func(c *gin.Context) {
		c.Next()
		if c.Request.Method == "POST" {
			close(commitStarted)
			<-commitAllowed
			committed.Store(1)
		}
	})
	r.GET("/api/feeds", func(c *gin.Context) { calls.Add(1); c.JSON(200, gin.H{"value": committed.Load()}) })
	r.POST("/api/feeds", func(c *gin.Context) { c.Status(204) })
	cacheRequest(r, "GET", "/api/feeds", 1)
	done := make(chan struct{})
	go func() { defer close(done); cacheRequest(r, "POST", "/api/feeds", 1) }()
	<-commitStarted
	cacheRequest(r, "GET", "/api/feeds", 1)
	cacheRequest(r, "GET", "/api/feeds", 1)
	if calls.Load() != 3 {
		t.Fatal("read during write was cached")
	}
	close(commitAllowed)
	<-done
	if w := cacheRequest(r, "GET", "/api/feeds", 1); w.Body.String() != `{"value":1}` {
		t.Fatal("commit was not covered by invalidation")
	}
}

func TestReadCacheBoundsExpiryAndUncacheableResponses(t *testing.T) {
	m := NewReadCache()
	m.maxItems, m.maxBytes = 2, 100
	now := time.Now()
	m.now = func() time.Time { return now }
	r := cacheRouter(m)
	var calls int
	r.GET("/api/feeds", func(c *gin.Context) {
		calls++
		switch c.Query("mode") {
		case "error":
			c.JSON(500, gin.H{"error": true})
		case "cookie":
			c.Header("Set-Cookie", "session=secret")
			c.JSON(200, gin.H{"ok": true})
		case "large":
			c.Data(200, "application/json", []byte(`"`+strings.Repeat("x", maxReadCacheBody)+`"`))
		default:
			c.JSON(200, gin.H{"calls": calls})
		}
	})
	for i := 0; i < 4; i++ {
		cacheRequest(r, "GET", fmt.Sprintf("/api/feeds?id=%d", i), 1)
	}
	if len(m.entries) != 2 || m.bytes > 100 {
		t.Fatal("unbounded cache")
	}
	before := calls
	cacheRequest(r, "GET", "/api/feeds?id=0", 1)
	if calls != before+1 {
		t.Fatal("LRU did not evict")
	}
	now = now.Add(11 * time.Second)
	cacheRequest(r, "GET", "/api/feeds?id=0", 1)
	if calls != before+2 {
		t.Fatal("expired entry was served")
	}
	for _, mode := range []string{"error", "cookie", "large"} {
		before = calls
		for i := 0; i < 2; i++ {
			w := cacheRequest(r, "GET", "/api/feeds?mode="+mode, 1)
			if mode == "large" && w.Body.Len() != maxReadCacheBody+2 {
				t.Fatal("large response truncated")
			}
		}
		if calls != before+2 {
			t.Fatalf("cached %s response", mode)
		}
	}
	if len(m.users) != 0 || len(m.flights) != 0 {
		t.Fatal("bookkeeping leaked")
	}
}

func TestReadCacheCompressionAndCancelledWaiter(t *testing.T) {
	m := NewReadCache()
	r := cacheRouter(m)
	started, release := make(chan struct{}), make(chan struct{})
	r.GET("/api/feeds", func(c *gin.Context) { close(started); <-release; c.JSON(200, gin.H{"feeds": 1}) })
	done := make(chan struct{})
	go func() { defer close(done); cacheRequest(r, "GET", "/api/feeds", 1) }()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest("GET", "/api/feeds", nil).WithContext(ctx)
	req.Header.Set("X-Test-User", "1")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 408 {
		t.Fatal("cancelled waiter did not stop")
	}
	close(release)
	<-done
	w = cacheRequest(r, "GET", "/api/feeds", 1, "Accept-Encoding", "gzip")
	gz, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(gz)
	if err != nil || string(body) != `{"feeds":1}` {
		t.Fatal("gzip cache representation corrupted", err)
	}
	_ = gz.Close()
	w = cacheRequest(r, "GET", "/api/feeds", 1, "Accept-Encoding", "gzip", "If-None-Match", w.Header().Get("ETag"))
	if w.Code != 304 || w.Body.Len() != 0 {
		t.Fatal("compressed conditional response has a body", w.Code, w.Body.Len())
	}
}

func TestReadCacheColdConditionalAndPanicCleanup(t *testing.T) {
	m := NewReadCache()
	r := gin.New()
	r.Use(gin.CustomRecovery(func(c *gin.Context, _ any) { c.AbortWithStatus(500) }))
	r.Use(func(c *gin.Context) { c.Set("userID", 1); c.Next() }, m.Middleware())
	panics := true
	calls := 0
	r.GET("/api/feeds", func(c *gin.Context) {
		calls++
		if panics {
			panic("fixture")
		}
		c.JSON(200, gin.H{"feeds": 1})
	})
	if w := cacheRequest(r, "GET", "/api/feeds", 1); w.Code != 500 {
		t.Fatal(w.Code)
	}
	if len(m.flights) != 0 || len(m.users) != 0 {
		t.Fatal("panic leaked singleflight/user state")
	}
	panics = false
	w := cacheRequest(r, "GET", "/api/feeds", 1)
	etag := w.Header().Get("ETag")
	// Expire the body, retaining only the client's validator.
	m.now = func() time.Time { return time.Now().Add(time.Minute) }
	w = cacheRequest(r, "GET", "/api/feeds", 1, "If-None-Match", etag)
	if w.Code != 304 || w.Body.Len() != 0 || calls != 3 {
		t.Fatal("cold revalidation did not reload then return 304")
	}
}

func TestReadCachePreservesOversizedDetailValidator(t *testing.T) {
	m := NewReadCache()
	r := cacheRouter(m)
	r.GET("/api/articles/:id", func(c *gin.Context) {
		c.Header("ETag", `"handler-validator"`)
		if c.GetHeader("If-None-Match") == `"handler-validator"` {
			c.Status(304)
			return
		}
		c.Data(200, "application/json", []byte(`"`+strings.Repeat("x", maxReadCacheBody)+`"`))
	})
	w := cacheRequest(r, "GET", "/api/articles/1", 1)
	if w.Code != 200 || len(m.entries) != 0 {
		t.Fatal("oversized detail was cached")
	}
	w = cacheRequest(r, "GET", "/api/articles/1", 1, "If-None-Match", w.Header().Get("ETag"))
	if w.Code != 304 || w.Body.Len() != 0 {
		t.Fatal("handler validator was suppressed")
	}
}

func TestReadCacheGlobalRestoreFencesOtherUsers(t *testing.T) {
	for _, route := range []string{"/api/admin/backups/restore", "/api/admin/backups/restore-upload"} {
		t.Run(route, func(t *testing.T) {
			m := NewReadCache()
			r := cacheRouter(m)
			var value, calls atomic.Int32
			started, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			defer unblock()
			r.GET("/api/feeds", func(c *gin.Context) {
				calls.Add(1)
				v := value.Load()
				if c.Query("slow") == "1" && v == 0 {
					close(started)
					<-release
				}
				c.JSON(200, gin.H{"value": v})
			})
			r.POST(route, func(c *gin.Context) {
				if !c.GetBool("isAdmin") {
					c.AbortWithStatus(403)
					return
				}
				// A read during restore must bypass the previous cached value
				// and must not fill an intermediate result into the cache.
				before := calls.Load()
				cacheRequest(r, "GET", "/api/feeds", 2)
				cacheRequest(r, "GET", "/api/feeds", 2)
				if calls.Load() != before+2 {
					t.Error("reads during global write were cached")
				}
				value.Store(1)
				c.Status(204)
			})
			cacheRequest(r, "GET", "/api/feeds", 2)
			before := calls.Load()
			cacheRequest(r, "POST", route, 1)
			cacheRequest(r, "GET", "/api/feeds", 2)
			if calls.Load() != before {
				t.Fatal("non-admin attempt invalidated another user")
			}
			oldDone := make(chan struct{})
			go func() { defer close(oldDone); cacheRequest(r, "GET", "/api/feeds?slow=1", 2) }()
			<-started
			cacheRequest(r, "POST", route, 1, "X-Test-Admin", "true")
			fresh := cacheRequest(r, "GET", "/api/feeds", 2)
			if fresh.Body.String() != `{"value":1}` {
				t.Error("admin restore left another user's cached response intact")
			}
			// A post-restore request must not join the pre-restore flight.
			newDone := make(chan *httptest.ResponseRecorder, 1)
			go func() { newDone <- cacheRequest(r, "GET", "/api/feeds?slow=1", 2) }()
			select {
			case w := <-newDone:
				if w.Body.String() != `{"value":1}` {
					t.Error("post-restore flight returned stale data")
				}
			case <-time.After(5 * time.Second):
				unblock()
				<-oldDone
				<-newDone
				t.Fatal("post-restore request joined an obsolete flight")
			}
			unblock()
			<-oldDone
			w := cacheRequest(r, "GET", "/api/feeds?slow=1", 2)
			if w.Body.String() != `{"value":1}` {
				t.Fatal("old leader repopulated cache after global restore")
			}
		})
	}
}

func TestReadCacheCancelledLeaderDoesNotPopulate(t *testing.T) {
	m := NewReadCache()
	r := cacheRouter(m)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	r.GET("/api/feeds", func(c *gin.Context) {
		calls++
		cancel()
		// Some handlers can still produce JSON after cancellation (e.g. a
		// secondary query failed but its error is intentionally not fatal).
		c.JSON(200, gin.H{"calls": calls})
	})
	req := httptest.NewRequest("GET", "/api/feeds", nil).WithContext(ctx)
	req.Header.Set("X-Test-User", "1")
	r.ServeHTTP(httptest.NewRecorder(), req)
	w := cacheRequest(r, "GET", "/api/feeds", 1)
	if calls != 2 || w.Body.String() != `{"calls":2}` {
		t.Fatal("cancelled leader populated the cache")
	}
}
