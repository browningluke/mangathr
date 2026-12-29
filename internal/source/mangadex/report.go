package mangadex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/browningluke/mangathr/v3/internal/httpx"
)

// reporter tells MangaDex@Home how each image fetch went, as the API docs ask:
// every attempt, successful or not, except from mangadex.org hosts.
// https://api.mangadex.org/docs/04-chapter/retrieving-chapter/
type reporter struct {
	next http.RoundTripper
	url  string // report endpoint
}

func (r reporter) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	res, err := r.next.RoundTrip(req)
	u := req.URL.String()
	switch {
	case strings.Contains(req.URL.Host, "mangadex.org") || canceled(req.Context()):
	case err != nil:
		r.send(u, false, false, 0, start)
	default:
		res.Body = &reportBody{ReadCloser: res.Body, r: r, ctx: req.Context(), url: u, start: start,
			ok: res.StatusCode == http.StatusOK, cached: strings.HasPrefix(res.Header.Get("X-Cache"), "HIT")}
	}
	return res, err
}

// canceled is true when we gave up on the fetch ourselves (e.g. a sibling page failed);
// timeouts are still the server's fault and get reported.
func canceled(ctx context.Context) bool { return errors.Is(ctx.Err(), context.Canceled) }

// reportBody reports on Close, so duration and bytes cover the whole body.
type reportBody struct {
	io.ReadCloser
	r               reporter
	ctx             context.Context
	url             string
	start           time.Time
	ok, cached, eof bool
	n               int
}

func (b *reportBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.n += n
	b.eof = b.eof || err == io.EOF
	return n, err
}

func (b *reportBody) Close() error {
	if !canceled(b.ctx) {
		b.r.send(b.url, b.ok && b.eof, b.cached, b.n, b.start)
	}
	return b.ReadCloser.Close()
}

// send posts the report in the background; a failed report never fails a download.
// ponytail: reports still in flight when the process exits are dropped.
func (r reporter) send(u string, ok, cached bool, n int, start time.Time) {
	body, _ := json.Marshal(map[string]any{
		"url": u, "success": ok, "cached": cached, "bytes": n, "duration": time.Since(start).Milliseconds(),
	})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, r.url, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", httpx.UserAgent)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			slog.Debug("mangadex@home report failed", "err", err)
			return
		}
		res.Body.Close()
	}()
}
