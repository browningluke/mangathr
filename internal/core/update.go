package core

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"sync"
	"time"

	"github.com/mattn/go-runewidth"
	"golang.org/x/sync/errgroup"

	"github.com/browningluke/mangathr/v3/internal/hook"
	"github.com/browningluke/mangathr/v3/internal/source"
	"github.com/browningluke/mangathr/v3/internal/store"
	"github.com/browningluke/mangathr/v3/internal/ui"
)

// Report is the outcome of checking one tracked manga.
type Report struct {
	Title   string   `json:"title"`
	Source  string   `json:"source"`
	ID      string   `json:"id"`
	New     int      `json:"new"`
	Results []Result `json:"chapters,omitempty"`
	Err     string   `json:"error,omitempty"`
}

// Failed reports whether the manga or any of its chapters failed.
func (r Report) Failed() bool { return r.Err != "" || Failed(r.Results) > 0 }

// Update checks each tracked manga for unseen chapters and downloads them,
// jobs at a time. Each chapter is marked seen as soon as it is on disk.
// With jobs > 1, lines from different manga interleave, each prefixed with its title.
func (a *App) Update(ctx context.Context, ms []*store.Manga, jobs int, dryRun bool) []Report {
	reports := make([]Report, len(ms))
	var mu sync.Mutex // one line at a time, so lines from parallel manga don't mix
	var g errgroup.Group
	g.SetLimit(jobs)
	for i, m := range ms {
		g.Go(func() error {
			w := a.Out // stream directly, with progress bars
			if jobs > 1 {
				w = &prefixWriter{mu: &mu, w: a.Out, prefix: runewidth.Truncate(m.Title, 24, "…") + " | "}
			}
			reports[i] = a.updateOne(ctx, w, m, jobs == 1, dryRun)
			return nil
		})
	}
	g.Wait()
	return reports
}

// prefixWriter writes each Write (one line, as fmt.Fprintln does) after prefix, under mu.
// ponytail: lines were fitted to the terminal without the prefix, so on a TTY
// they may wrap; -j > 1 is mostly for logs, where nothing is cut.
type prefixWriter struct {
	mu     *sync.Mutex
	w      io.Writer
	prefix string
}

func (p *prefixWriter) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, err := io.WriteString(p.w, p.prefix); err != nil {
		return 0, err
	}
	return p.w.Write(b)
}

// saveTimeout bounds DB writes and hook flushes that must finish after an
// interrupt (SIGTERM, k8s eviction), so they run without the run's context.
const saveTimeout = 10 * time.Second

// Detached is ctx without its cancellation, limited to saveTimeout.
func Detached(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
}

func (a *App) updateOne(ctx context.Context, w io.Writer, m *store.Manga, bars, dryRun bool) Report {
	r := Report{Title: m.Title, Source: m.Source, ID: m.MangaID}
	hc := hook.Context{Manga: hook.Manga{Title: m.Title, Source: m.Source}}

	fail := func(err error) Report {
		r.Err = err.Error()
		fmt.Fprintln(w, ui.Line("", m.Title, ": error"))
		fmt.Fprintf(w, "    %v\n", err)
		hc.Error = &hook.Error{Message: r.Err}
		if herr := a.Hooks.Fire(ctx, hook.UpdateError, hc); herr != nil {
			r.Err += "; " + herr.Error()
		}
		return r
	}

	s, err := a.Source(m.Source)
	if err != nil {
		return fail(err)
	}
	db, err := a.DB(ctx)
	if err != nil {
		return fail(err)
	}
	ids, err := db.SeenIDs(ctx, m)
	if err != nil {
		return fail(fmt.Errorf("reading seen chapters: %w", err))
	}
	chs, err := a.Chapters(ctx, s, source.Manga{ID: m.MangaID, Title: m.Title}, m.FilteredGroups, m.ExcludedGroups)
	if err != nil {
		return fail(fmt.Errorf("chapters: %w", err))
	}
	seen := map[string]bool{}
	for _, id := range ids {
		seen[id] = true
	}
	unseen := source.Unseen(chs, seen)
	r.New = len(unseen)
	if r.New == 0 {
		fmt.Fprintln(w, ui.Line("", m.Title, ": up to date"))
	} else {
		fmt.Fprintln(w, ui.Line("", m.Title, fmt.Sprintf(": %d new", r.New)))
		dir := filepath.Join(a.Cfg.Download.UpdatePath, m.Mapping) // stored as-is: v2 rows must keep their directory
		markSeen := func(c source.Chapter) error {
			ctx, cancel := Detached(ctx) // a chapter on disk must be recorded, even mid-shutdown
			defer cancel()
			return db.MarkSeen(ctx, m, []store.Seen{{ID: c.ID, Num: c.Num, Title: c.Title}})
		}
		r.Results = a.Download(ctx, w, s, m.Title, dir, unseen, DownloadOpts{DryRun: dryRun, Bars: bars, Unseen: true, Seen: markSeen})
	}

	if dryRun {
		return r
	}

	for _, res := range r.Results {
		if OnDisk(res) {
			hc.Chapter.Count++
		}
	}
	if st, ok := Sizes(r.Results); ok {
		hc.Chapter.SizeBefore, hc.Chapter.SizeAfter = st.Before, st.After
	}
	if n := Failed(r.Results); n > 0 {
		return fail(fmt.Errorf("%d of %d chapters failed", n, r.New))
	}
	if err := a.Hooks.Fire(ctx, hook.UpdateSuccess, hc); err != nil {
		r.Err = err.Error()
	}
	return r
}
