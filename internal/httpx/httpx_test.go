package httpx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetries(t *testing.T) {
	backoff = time.Millisecond
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		switch r.URL.Path {
		case "/flaky":
			if n == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(429)
				return
			}
			w.Write([]byte("ok"))
		case "/missing":
			w.WriteHeader(404)
		case "/down":
			w.WriteHeader(503)
		}
	}))
	defer srv.Close()
	c := New(0, 3)
	ctx := context.Background()

	if b, err := c.Get(ctx, srv.URL+"/flaky", nil); err != nil || string(b) != "ok" || hits.Load() != 2 {
		t.Fatalf("flaky: %q %v hits=%d", b, err, hits.Load())
	}

	hits.Store(0)
	if _, err := c.Get(ctx, srv.URL+"/missing", nil); !IsStatus(err, 404) || hits.Load() != 1 {
		t.Fatalf("404 should not retry: %v hits=%d", err, hits.Load())
	}

	hits.Store(0)
	if _, err := c.Get(ctx, srv.URL+"/down", nil); !IsStatus(err, 503) || hits.Load() != 4 {
		t.Fatalf("503 should retry 3 times: %v hits=%d", err, hits.Load())
	}
}
