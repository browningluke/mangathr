// Package convert runs pages through a user-supplied encoder (cjxl, avifenc,
// cwebp…) and keeps size statistics. mangathr ships no encoders.
package convert

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/browningluke/mangathr/v3/internal/config"
)

// Stats are page and byte counts, summed per chapter and per run.
type Stats struct {
	Pages     int   `json:"pages"`     // pages seen
	Converted int   `json:"converted"` // stored as the encoder's output
	Kept      int   `json:"kept"`      // eligible, but the original was stored (larger output, or keep_original after an error)
	Failed    int   `json:"failed"`    // encoder errors (whether or not the original was kept)
	Before    int64 `json:"before"`    // bytes in
	After     int64 `json:"after"`     // bytes stored
}

func (s *Stats) Add(o Stats) {
	s.Pages += o.Pages
	s.Converted += o.Converted
	s.Kept += o.Kept
	s.Failed += o.Failed
	s.Before += o.Before
	s.After += o.After
}

// Pct is the size change in percent: -37 when After is 63% of Before.
func (s Stats) Pct() float64 {
	if s.Before == 0 {
		return 0
	}
	return 100 * float64(s.After-s.Before) / float64(s.Before)
}

// Summary is e.g. "4.1 MB → 2.6 MB (-37%)".
func (s Stats) Summary() string {
	return fmt.Sprintf("%s → %s (%+.0f%%)", Bytes(s.Before), Bytes(s.After), s.Pct())
}

// Bytes formats n in decimal units: 2.6 MB.
func Bytes(n int64) string {
	const unit = 1000
	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "kMGTPE"[exp])
}

// Converter is safe for concurrent use; at most cfg.Workers encoders run at once.
type Converter struct {
	cfg config.Convert
	sem chan struct{}
}

// New returns nil when conversion is off.
func New(cfg config.Convert) *Converter {
	if cfg.Command == "" {
		return nil
	}
	return &Converter{cfg: cfg, sem: make(chan struct{}, cfg.Workers)}
}

// Check reports a missing encoder before any work starts.
func (c *Converter) Check() error {
	if c == nil {
		return nil
	}
	if _, err := exec.LookPath(c.cfg.Command); err != nil {
		return fmt.Errorf("download.convert.command: %q not found in PATH", c.cfg.Command)
	}
	return nil
}

// Tag is the value of the {converted} filename variable for a chapter with
// converted pages: the target extension without the dot ("jxl"). "" when c is nil.
func (c *Converter) Tag() string {
	if c == nil {
		return ""
	}
	return strings.TrimPrefix(c.cfg.Ext, ".")
}

// Wants reports whether a page named name would be run through the encoder.
func (c *Converter) Wants(name string) bool {
	if c == nil {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	if ext == strings.ToLower(c.cfg.Ext) {
		return false // already converted: never re-encode
	}
	return slices.Contains(c.cfg.Inputs, "*") || slices.ContainsFunc(c.cfg.Inputs, func(in string) bool {
		return strings.EqualFold(in, ext) || (ext == ".jpg" && strings.EqualFold(in, ".jpeg")) || (ext == ".jpeg" && strings.EqualFold(in, ".jpg"))
	})
}

// Page converts one page, returning the name and bytes to store.
func (c *Converter) Page(ctx context.Context, name string, b []byte) (string, []byte, Stats, error) {
	st := Stats{Pages: 1, Before: int64(len(b)), After: int64(len(b))}
	if !c.Wants(name) {
		return name, b, st, nil
	}
	out, err := c.run(ctx, name, b)
	if err != nil {
		st.Failed = 1
		if c.cfg.OnError == "keep_original" && ctx.Err() == nil {
			st.Kept = 1
			return name, b, st, nil
		}
		return "", nil, st, fmt.Errorf("convert %s: %w", name, err)
	}
	if c.cfg.Keep == "smaller" && len(out) >= len(b) {
		st.Kept = 1
		return name, b, st, nil
	}
	st.Converted, st.After = 1, int64(len(out))
	return strings.TrimSuffix(name, filepath.Ext(name)) + c.cfg.Ext, out, st, nil
}

func (c *Converter) run(ctx context.Context, name string, b []byte) ([]byte, error) {
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	dir, err := os.MkdirTemp("", "mangathr-convert-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in, out := filepath.Join(dir, "in"+filepath.Ext(name)), filepath.Join(dir, "out"+c.cfg.Ext)
	if err := os.WriteFile(in, b, 0o600); err != nil {
		return nil, err
	}

	r := strings.NewReplacer("{in}", in, "{out}", out, "{threads}", strconv.Itoa(c.cfg.Threads))
	args := make([]string, len(c.cfg.Args))
	for i, a := range c.cfg.Args {
		args[i] = r.Replace(a)
	}
	cmd := exec.CommandContext(ctx, c.cfg.Command, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if msg := lastLine(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%s: %w: %s", c.cfg.Command, err, msg)
		}
		return nil, fmt.Errorf("%s: %w", c.cfg.Command, err)
	}
	res, err := os.ReadFile(out)
	if err == nil && len(res) == 0 {
		err = errors.New("empty output")
	}
	if err != nil {
		return nil, fmt.Errorf("%s wrote no output: %w", c.cfg.Command, err)
	}
	return res, nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
