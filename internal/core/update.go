package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sync"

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
// jobs at a time. Successful (and already-present) chapters are marked seen.
func (a *App) Update(ctx context.Context, ms []*store.Manga, jobs int, dryRun bool) []Report {
	reports := make([]Report, len(ms))
	var mu sync.Mutex // serialises output so each manga's lines stay together
	var g errgroup.Group
	g.SetLimit(jobs)
	for i, m := range ms {
		g.Go(func() error {
			var buf bytes.Buffer
			w := io.Writer(&buf)
			if jobs == 1 {
				w = a.Out // stream directly, with progress bars
			}
			reports[i] = a.updateOne(ctx, w, m, jobs == 1, dryRun)
			mu.Lock()
			a.Out.Write(buf.Bytes())
			mu.Unlock()
			return nil
		})
	}
	g.Wait()
	return reports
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
	if _, err := s.Lookup(ctx, m.MangaID); err != nil {
		return fail(fmt.Errorf("lookup: %w", err))
	}
	chs, err := a.Chapters(ctx, s, source.Manga{ID: m.MangaID, Title: m.Title}, m.FilteredGroups, m.ExcludedGroups)
	if err != nil {
		return fail(fmt.Errorf("chapters: %w", err))
	}
	seen := map[string]bool{}
	for _, c := range m.Edges.Chapters {
		seen[c.ChapterID] = true
	}
	unseen := source.Unseen(chs, seen)
	r.New = len(unseen)
	if r.New == 0 {
		fmt.Fprintln(w, ui.Line("", m.Title, ": up to date"))
	} else {
		fmt.Fprintln(w, ui.Line("", m.Title, fmt.Sprintf(": %d new", r.New)))
		dir := filepath.Join(a.Cfg.Download.UpdatePath, m.Mapping) // stored as-is: v2 rows must keep their directory
		r.Results = a.Download(ctx, w, s, m.Title, dir, unseen, DownloadOpts{DryRun: dryRun, Bars: bars, Unseen: true})
	}

	if dryRun {
		return r
	}

	var done []store.Seen
	for _, res := range r.Results {
		if res.Err == "" {
			done = append(done, store.Seen{ID: res.Chapter.ID, Num: res.Chapter.Num, Title: res.Chapter.Title})
		}
	}
	db, err := a.DB(ctx)
	if err == nil {
		err = db.MarkSeen(ctx, m, done)
	}
	if err != nil {
		return fail(fmt.Errorf("saving chapters: %w", err))
	}

	if n := Failed(r.Results); n > 0 {
		return fail(fmt.Errorf("%d of %d chapters failed", n, r.New))
	}
	hc.Chapter.Count = len(done)
	if st, ok := Sizes(r.Results); ok {
		hc.Chapter.SizeBefore, hc.Chapter.SizeAfter = st.Before, st.After
	}
	if err := a.Hooks.Fire(ctx, hook.UpdateSuccess, hc); err != nil {
		r.Err = err.Error()
	}
	return r
}

// ErrFailures is returned (wrapped) when an update finished with failures.
var ErrFailures = errors.New("update finished with failures")
