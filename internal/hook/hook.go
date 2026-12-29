// Package hook fires user-configured notifications (Discord, HTTP webhooks,
// local commands) on lifecycle events. Hook types register a constructor; the
// Dispatcher owns everything they share (event filter, aggregation, gating).
package hook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"text/template"

	"gopkg.in/yaml.v3"

	"github.com/browningluke/mangathr/v3/internal/convert"
)

const (
	DownloadChapter = "download.chapter"
	UpdateSuccess   = "update.success"
	UpdateError     = "update.error"
)

var events = []string{DownloadChapter, UpdateSuccess, UpdateError}

// Context is the template data for a single event.
type Context struct {
	Event   string
	Manga   Manga
	Chapter Chapter
	Error   *Error // nil unless an error event
}

type Manga struct{ Title, Source string }

type Chapter struct {
	Num, Title, Path, Lang, Groups string
	Count                          int // chapters downloaded (1 for download.chapter)
	// Page bytes before/after download.convert. For update.success: the manga's
	// totals (0 when conversion is off).
	SizeBefore, SizeAfter int64
}

type Error struct{ Message string }

// Aggregate is the template data when a hook has aggregate: true. Items holds
// only events that downloaded something or failed; the counts cover every event.
type Aggregate struct {
	Event                                string
	Items                                []Context
	ChapterCount, ErrorCount, MangaCount int
	SizeBefore, SizeAfter                int64
}

// Sender delivers rendered data (a Context or an Aggregate).
type Sender interface {
	Send(ctx context.Context, data any) error
}

// Common is embedded (yaml:",inline") in every hook type's config.
type Common struct {
	Type         string   `yaml:"type"`
	Name         string   `yaml:"name"`
	On           []string `yaml:"on"`
	Aggregate    bool     `yaml:"aggregate"`
	AbortOnError bool     `yaml:"abortOnError"`
	FireIfEmpty  bool     `yaml:"fireIfEmpty"`
}

var types = map[string]func(*yaml.Node) (Sender, error){}

// Register adds a hook type; call from init().
func Register(typ string, f func(*yaml.Node) (Sender, error)) { types[typ] = f }

type hook struct {
	Common
	s   Sender
	buf []Context
}

type Dispatcher struct {
	mu    sync.Mutex
	hooks []*hook
}

// New builds a dispatcher from the config's hooks list.
func New(nodes []yaml.Node) (*Dispatcher, error) {
	d := &Dispatcher{}
	var errs []error
	for i := range nodes {
		n := &nodes[i]
		var c Common
		if err := n.Decode(&c); err != nil {
			errs = append(errs, fmt.Errorf("hooks[%d]: %w", i, err))
			continue
		}
		where := fmt.Sprintf("hooks[%d] (%s)", i, c.Name)
		if c.Name == "" {
			errs = append(errs, fmt.Errorf("%s: name is required", where))
		}
		if len(c.On) == 0 {
			errs = append(errs, fmt.Errorf("%s: on must list at least one event", where))
		}
		for _, e := range c.On {
			if !slices.Contains(events, e) {
				errs = append(errs, fmt.Errorf("%s: unknown event %q (have: %v)", where, e, events))
			}
		}
		mk, ok := types[c.Type]
		if !ok {
			errs = append(errs, fmt.Errorf("%s: unknown type %q", where, c.Type))
			continue
		}
		s, err := mk(n)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", where, err))
			continue
		}
		d.hooks = append(d.hooks, &hook{Common: c, s: s})
	}
	return d, errors.Join(errs...)
}

// Fire delivers c to every hook listening for event (aggregate hooks buffer it).
// It returns an error only if a failing hook has abortOnError set.
func (d *Dispatcher) Fire(ctx context.Context, event string, c Context) error {
	if d == nil {
		return nil
	}
	c.Event = event
	var errs []error
	for _, h := range d.hooks {
		if !slices.Contains(h.On, event) {
			continue
		}
		if h.Aggregate {
			d.mu.Lock()
			h.buf = append(h.buf, c)
			d.mu.Unlock()
			continue
		}
		if !h.FireIfEmpty && c.Chapter.Count == 0 && c.Error == nil {
			continue
		}
		errs = append(errs, h.send(ctx, c))
	}
	return errors.Join(errs...)
}

// Flush sends every aggregate hook's buffered events. Call once at the end of a run.
func (d *Dispatcher) Flush(ctx context.Context) error {
	if d == nil {
		return nil
	}
	var errs []error
	for _, h := range d.hooks {
		if !h.Aggregate {
			continue
		}
		d.mu.Lock()
		buf := h.buf
		h.buf = nil
		d.mu.Unlock()

		var a Aggregate
		seen := map[string]bool{}
		for _, c := range buf {
			if c.Chapter.Count > 0 || c.Error != nil {
				a.Items = append(a.Items, c)
			}
			a.Event = c.Event
			a.ChapterCount += c.Chapter.Count
			a.SizeBefore += c.Chapter.SizeBefore
			a.SizeAfter += c.Chapter.SizeAfter
			if c.Error != nil {
				a.ErrorCount++
			}
			seen[c.Manga.Source+"/"+c.Manga.Title] = true
		}
		a.MangaCount = len(seen)
		if !h.FireIfEmpty && a.ChapterCount == 0 && a.ErrorCount == 0 {
			continue
		}
		errs = append(errs, h.send(ctx, a))
	}
	return errors.Join(errs...)
}

func (h *hook) send(ctx context.Context, data any) error {
	err := h.s.Send(ctx, data)
	if err == nil {
		return nil
	}
	if h.AbortOnError {
		return fmt.Errorf("hook %q: %w", h.Name, err)
	}
	slog.Warn("hook failed", "hook", h.Name, "err", err)
	return nil
}

var funcs = template.FuncMap{"bytes": convert.Bytes} // {{ bytes .SizeAfter }} → "2.6 MB"

// Template parses a text/template, naming errors after field.
func Template(field, s string) (*template.Template, error) {
	t, err := template.New(field).Option("missingkey=error").Funcs(funcs).Parse(s)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", field, err)
	}
	return t, nil
}

// Render executes t against data.
func Render(t *template.Template, data any) (string, error) {
	var b bytes.Buffer
	err := t.Execute(&b, data)
	return b.String(), err
}
