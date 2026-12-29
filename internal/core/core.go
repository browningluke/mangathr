// Package core is mangathr's behaviour: everything the CLI commands do, minus
// flag parsing and prompting. Commands decide *what*; core does it.
package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/browningluke/mangathr/v3/internal/config"
	"github.com/browningluke/mangathr/v3/internal/convert"
	"github.com/browningluke/mangathr/v3/internal/download"
	"github.com/browningluke/mangathr/v3/internal/hook"
	"github.com/browningluke/mangathr/v3/internal/source"
	"github.com/browningluke/mangathr/v3/internal/store"
	"github.com/browningluke/mangathr/v3/internal/ui"
)

type App struct {
	Cfg   *config.Config
	Out   io.Writer // human-readable progress; io.Discard for --json
	DL    *download.Downloader
	Conv  *convert.Converter // nil = conversion off; shared so workers caps the whole process
	Hooks *hook.Dispatcher

	sources map[string]Src // by lowercase name

	dbOnce sync.Once
	db     *store.Store
	dbErr  error
}

// Src is a configured source instance plus its registry info.
type Src struct {
	source.Source
	source.Info
}

// New validates the whole config (core, sources, hooks, metadata) and builds the app.
func New(cfg *config.Config, out io.Writer) (*App, error) {
	a := &App{Cfg: cfg, Out: out, sources: map[string]Src{}}
	var errs []error
	for name := range cfg.Sources {
		if _, err := source.Find(name); err != nil {
			errs = append(errs, fmt.Errorf("sources.%s: %w", name, err))
		}
	}
	for _, info := range source.All() {
		var n *yaml.Node
		if node, ok := cfg.Sources[info.Name]; ok {
			n = &node
		}
		s, err := info.New(n)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		a.sources[info.Name] = Src{s, info}
	}
	var err error
	a.Conv = convert.New(cfg.Download.Convert)
	if a.DL, err = download.New(cfg.Download, a.Conv); err != nil {
		errs = append(errs, err)
	}
	if a.Hooks, err = hook.New(cfg.Hooks); err != nil {
		errs = append(errs, err)
	}
	return a, errors.Join(errs...)
}

// Source returns the configured source by name or display name.
func (a *App) Source(name string) (Src, error) {
	info, err := source.Find(name)
	if err != nil {
		return Src{}, err
	}
	return a.sources[info.Name], nil
}

// DB opens the database on first use (download doesn't need one).
func (a *App) DB(ctx context.Context) (*store.Store, error) {
	a.dbOnce.Do(func() { a.db, a.dbErr = store.Open(ctx, a.Cfg.Database) })
	return a.db, a.dbErr
}

// Lock opens the database and makes this the only run writing to it (and to
// download.updatePath) until Close. Commands that change tracked manga call it first.
func (a *App) Lock(ctx context.Context) error {
	db, err := a.DB(ctx)
	if err != nil {
		return err
	}
	return db.Lock(ctx)
}

func (a *App) Close() error {
	if a.db != nil {
		return a.db.Close()
	}
	return nil
}

// Chapters lists m's chapters with the source's configured group filters plus include/exclude applied.
func (a *App) Chapters(ctx context.Context, s Src, m source.Manga, include, exclude []string) ([]source.Chapter, error) {
	chs, err := s.Chapters(ctx, m)
	if err != nil {
		return nil, err
	}
	g := s.Settings().Groups
	return source.FilterGroups(chs, union(include, g.Include), union(exclude, g.Exclude)), nil
}

func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, s := range b {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func (a *App) template(s Src) string {
	if t := s.Settings().Template; t != "" {
		return t
	}
	return a.Cfg.Download.Template
}

// Result is the outcome of one chapter.
type Result struct {
	Chapter source.Chapter `json:"chapter"`
	Path    string         `json:"path,omitempty"`
	Skipped bool           `json:"skipped,omitempty"` // already on disk
	Err     string         `json:"error,omitempty"`
	Size    *convert.Stats `json:"size,omitempty"` // set when download.convert is on
}

// DownloadOpts tune Download.
type DownloadOpts struct {
	DryRun bool
	Bars   bool // progress bar per chapter
	// Unseen marks chs as known-new (update): if a chapter's name is already
	// taken on disk, it's a different chapter, so it gets a suffix instead of being skipped.
	Unseen bool
	// Seen is called for each chapter as soon as it is on disk, even if a later
	// step (external metadata, an abortOnError hook) failed. Its error is added to the result.
	Seen func(source.Chapter) error
}

// Download fetches chs (oldest first) into dir, reporting to w.
func (a *App) Download(ctx context.Context, w io.Writer, s Src, series, dir string, chs []source.Chapter, o DownloadOpts) []Result {
	chs = slices.Clone(chs)
	slices.SortStableFunc(chs, func(x, y source.Chapter) int { return cmp.Compare(x.Sort, y.Sort) })

	var out []Result
	names := map[string]bool{}
	for _, c := range chs {
		if ctx.Err() != nil {
			out = append(out, Result{Chapter: c, Err: ctx.Err().Error()})
			continue
		}
		job := download.Job{Dir: dir, Template: a.template(s), Source: s.Display, Series: series, Chapter: c}
		if names[a.DL.Path(job)] || (o.Unseen && a.DL.Existing(job) != "") { // same name, different chapter: keep both
			job.Suffix = " [" + strings.SplitN(c.ID, "-", 2)[0] + "]"
		}
		names[a.DL.Path(job)] = true
		if o.DryRun {
			fmt.Fprintln(w, ui.Line("  would download ", filepath.Base(a.DL.Path(job)), ""))
			out = append(out, Result{Chapter: c, Path: a.DL.Path(job)})
			continue
		}
		r := a.chapter(ctx, w, s, job, o.Bars)
		if o.Seen != nil && OnDisk(r) {
			if err := o.Seen(c); err != nil {
				r.Err = strings.TrimPrefix(r.Err+"; saving chapter: "+err.Error(), "; ")
				failLine(w, source.Label(c), err)
			}
		}
		out = append(out, r)
	}
	return out
}

// OnDisk reports whether r's chapter is in place (downloaded or already there),
// even if a step after writing it failed.
func OnDisk(r Result) bool { return r.Skipped || r.Path != "" }

func (a *App) chapter(ctx context.Context, w io.Writer, s Src, job download.Job, bars bool) Result {
	r := Result{Chapter: job.Chapter}
	label := source.Label(job.Chapter)
	pages, err := s.Pages(ctx, job.Chapter)
	if err != nil {
		r.Err = err.Error()
		failLine(w, label, err)
		return r
	}

	var tick func()
	if bars {
		bar := ui.Progress(len(pages), "  "+label)
		defer bar.Finish()
		tick = func() { bar.Add(1) }
	}
	var st convert.Stats
	r.Path, st, err = a.DL.Chapter(ctx, pages, job, tick)
	if a.Conv != nil && !errors.Is(err, download.ErrExists) {
		r.Size = &st
	}
	switch {
	case errors.Is(err, download.ErrExists):
		r.Skipped = true
		fmt.Fprintln(w, ui.Line("  - ", label, "  (already downloaded)"))
		return r
	case err != nil:
		r.Err = err.Error()
		failLine(w, label, err)
		return r
	}
	okLine(w, label, r.Size)

	hc := hook.Context{Manga: hook.Manga{Title: job.Series, Source: s.Display}}
	hc.Chapter = hook.Chapter{Num: job.Chapter.Num, Title: job.Chapter.Title, Path: r.Path,
		Lang: job.Chapter.Lang, Groups: strings.Join(job.Chapter.Groups, ", "), Count: 1,
		SizeBefore: st.Before, SizeAfter: st.After}
	if err := a.Hooks.Fire(ctx, hook.DownloadChapter, hc); err != nil {
		r.Err = err.Error() // abortOnError hook: reported as failed; the file stays and is marked seen
		failLine(w, label, err)
	}
	return r
}

// Chapter result lines: status and sizes first, at fixed width, then the name,
// which is the only part shortened to fit the terminal. Errors go on their own
// line, in full.
//
//	✓  -37%   4.1 MB → 2.6 MB    Chapter 256 - What Does It Matter? (en) [Group]
//	✗ Chapter 3 (en)
//	    cjxl: exit status 1
func okLine(w io.Writer, name string, size *convert.Stats) {
	if size == nil {
		fmt.Fprintln(w, ui.Line("  ✓ ", name, ""))
		return
	}
	fmt.Fprintln(w, ui.Line("  ✓ "+sizeCol(*size)+"  ", name, kept(*size)))
}

func failLine(w io.Writer, name string, err error) {
	fmt.Fprintln(w, ui.Line("  ✗ ", name, ""))
	fmt.Fprintf(w, "      %v\n", err)
}

// sizeCol is " -37%   4.1 MB → 2.6 MB  ", the same width for every chapter.
func sizeCol(s convert.Stats) string {
	pct := 0.0
	if s.Before > 0 {
		pct = 100 * float64(s.After-s.Before) / float64(s.Before)
	}
	return fmt.Sprintf("%5s  %8s → %-8s", fmt.Sprintf("%+.0f%%", pct), convert.Bytes(s.Before), convert.Bytes(s.After))
}

func kept(s convert.Stats) string {
	if s.Kept == 0 {
		return ""
	}
	return fmt.Sprintf("  (%d kept)", s.Kept) // short: it's never trimmed, the name is
}

// Sizes sums the conversion stats of rs; ok is false when conversion was off.
func Sizes(rs []Result) (total convert.Stats, ok bool) {
	for _, r := range rs {
		if r.Size != nil {
			total.Add(*r.Size)
			ok = true
		}
	}
	return total, ok
}

// SizeSummary is the end-of-run line, e.g.
// "Converted 412/420 pages: 96.3 MB → 61.0 MB (-37%), saved 35.3 MB; 8 kept original".
func SizeSummary(s convert.Stats) string {
	out := fmt.Sprintf("Converted %d/%d pages: %s, saved %s", s.Converted, s.Pages, s.Summary(), convert.Bytes(s.Before-s.After))
	if s.Kept > 0 {
		out += fmt.Sprintf("; %d kept original", s.Kept)
	}
	if s.Failed > 0 {
		out += fmt.Sprintf("; %d encoder error(s)", s.Failed)
	}
	return out
}

// Failed counts results with errors.
func Failed(rs []Result) int {
	n := 0
	for _, r := range rs {
		if r.Err != "" {
			n++
		}
	}
	return n
}
