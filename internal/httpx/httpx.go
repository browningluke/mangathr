// Package httpx is the one HTTP client every source and the downloader use:
// context-aware, retrying with backoff, honouring Retry-After, optionally rate limited.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"golang.org/x/time/rate"
)

// UserAgent is sent on every request unless the caller sets one.
var UserAgent = "mangathr"

// backoff is the first retry delay; doubled per attempt, capped at 30s.
var backoff = 500 * time.Millisecond

// maxRetryAfter is the longest Retry-After we wait out; longer ones fail the request.
const maxRetryAfter = 5 * time.Minute

type StatusError struct {
	Method, URL string
	Code        int
}

func (e *StatusError) Error() string { return fmt.Sprintf("%s %s: HTTP %d", e.Method, e.URL, e.Code) }

// IsStatus reports whether err is a StatusError with the given code.
func IsStatus(err error, code int) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Code == code
}

type Client struct {
	HTTP    *http.Client
	Limiter *rate.Limiter // nil = unlimited
	Retries int
}

// New returns a client limited to rps requests/second (0 = unlimited).
func New(rps float64, retries int) *Client {
	c := &Client{HTTP: &http.Client{Timeout: 60 * time.Second}, Retries: retries}
	if rps > 0 {
		c.Limiter = rate.NewLimiter(rate.Limit(rps), 1)
	}
	return c
}

// Get fetches url and returns the body. Network errors, 429 and 5xx are retried.
func (c *Client) Get(ctx context.Context, url string, h http.Header) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range h {
		req.Header[k] = v
	}
	return c.Do(req)
}

// JSON fetches url and decodes the body into v.
func (c *Client) JSON(ctx context.Context, url string, v any) error {
	b, err := c.Get(ctx, url, nil)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("decode %s: %w", url, err)
	}
	return nil
}

// Do sends req, retrying only requests without a body (or with GetBody set).
func (c *Client) Do(req *http.Request) ([]byte, error) {
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", UserAgent)
	}
	retryable := req.Body == nil || req.GetBody != nil

	for attempt := 0; ; attempt++ {
		if c.Limiter != nil {
			if err := c.Limiter.Wait(req.Context()); err != nil {
				return nil, err
			}
		}
		if attempt > 0 && req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			req.Body = body
		}

		body, wait, err := c.once(req)
		if err == nil || wait < 0 || !retryable || attempt >= c.Retries {
			return body, err
		}
		if wait == 0 {
			wait = min(backoff<<attempt, 30*time.Second)
		}
		slog.Debug("retrying", "url", req.URL.String(), "in", wait, "err", err)
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-time.After(wait):
		}
	}
}

// once performs a single attempt. wait < 0 means "don't retry"; wait == 0 means default backoff.
func (c *Client) once(req *http.Request) ([]byte, time.Duration, error) {
	res, err := c.HTTP.Do(req)
	if err != nil {
		if req.Context().Err() != nil {
			return nil, -1, req.Context().Err()
		}
		return nil, 0, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, 0, err
	}
	if res.StatusCode < 300 {
		return body, 0, nil
	}
	serr := &StatusError{Method: req.Method, URL: req.URL.String(), Code: res.StatusCode}
	if res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
		wait := retryAfter(res.Header)
		if wait > maxRetryAfter {
			return nil, -1, fmt.Errorf("%w (server asked to retry in %s)", serr, wait.Round(time.Second))
		}
		return nil, wait, serr
	}
	return nil, -1, serr
}

func retryAfter(h http.Header) time.Duration {
	if s, err := strconv.Atoi(h.Get("Retry-After")); err == nil {
		return time.Duration(s) * time.Second
	}
	// MangaDex: unix timestamp at which the limit resets.
	if ts, err := strconv.ParseInt(h.Get("X-RateLimit-Retry-After"), 10, 64); err == nil {
		if d := time.Until(time.Unix(ts, 0)); d > 0 {
			return d
		}
	}
	return 0
}
