// Package core is mangathr's behaviour: everything the CLI commands do, minus
// flag parsing and prompting. Commands decide *what*; core does it.
package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/browningluke/mangathr/v3/internal/config"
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
	if a.DL, err = download.New(cfg.Download); err != nil {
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
}

// DownloadOpts tune Download.
type DownloadOpts struct {
	DryRun bool
	Bars   bool // progress bar per chapter
	// Unseen marks chs as known-new (update): if a chapter's name is already
	// taken on disk, it's a different chapter, so it gets a suffix instead of being skipped.
	Unseen bool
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
		if names[a.DL.Path(job)] || (o.Unseen && exists(a.DL.Path(job))) { // same name, different chapter: keep both
			job.Suffix = " [" + strings.SplitN(c.ID, "-", 2)[0] + "]"
		}
		names[a.DL.Path(job)] = true
		if o.DryRun {
			fmt.Fprintf(w, "  would download %s\n", a.DL.Path(job))
			out = append(out, Result{Chapter: c, Path: a.DL.Path(job)})
			continue
		}
		out = append(out, a.chapter(ctx, w, s, job, o.Bars))
	}
	return out
}

func (a *App) chapter(ctx context.Context, w io.Writer, s Src, job download.Job, bars bool) Result {
	r := Result{Chapter: job.Chapter}
	label := source.Label(job.Chapter)
	pages, err := s.Pages(ctx, job.Chapter)
	if err != nil {
		r.Err = err.Error()
		fmt.Fprintf(w, "  ✗ %s: %v\n", label, err)
		return r
	}

	var tick func()
	if bars {
		bar := ui.Progress(len(pages), "  "+label)
		defer bar.Finish()
		tick = func() { bar.Add(1) }
	}
	r.Path, err = a.DL.Chapter(ctx, pages, job, tick)
	switch {
	case errors.Is(err, download.ErrExists):
		r.Skipped = true
		fmt.Fprintf(w, "  - %s: already downloaded\n", label)
		return r
	case err != nil:
		r.Err = err.Error()
		fmt.Fprintf(w, "  ✗ %s: %v\n", label, err)
		return r
	}
	fmt.Fprintf(w, "  ✓ %s\n", label)

	hc := hook.Context{Manga: hook.Manga{Title: job.Series, Source: s.Display}}
	hc.Chapter = hook.Chapter{Num: job.Chapter.Num, Title: job.Chapter.Title, Path: r.Path,
		Lang: job.Chapter.Lang, Groups: strings.Join(job.Chapter.Groups, ", "), Count: 1}
	if err := a.Hooks.Fire(ctx, hook.DownloadChapter, hc); err != nil {
		r.Err = err.Error() // abortOnError hook: chapter counts as failed and is retried next update
		fmt.Fprintf(w, "  ✗ %s: %v\n", label, err)
	}
	return r
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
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
