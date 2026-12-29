package core

import (
	"context"
	"fmt"
	"io"

	"github.com/browningluke/mangathr/v3/internal/source"
	"github.com/browningluke/mangathr/v3/internal/store"
	"github.com/browningluke/mangathr/v3/internal/ui"
)

// SyncReport lists what a sync changed (or would change, on dry run).
type SyncReport struct {
	Source    string   `json:"source"`
	Tracked   []string `json:"tracked,omitempty"`
	Untracked []string `json:"untracked,omitempty"`
	Errors    []string `json:"errors,omitempty"`
}

// Sync tracks every manga the source's account follows that isn't tracked yet
// (from now on, like track's default) and, with prune, untracks the rest.
func (a *App) Sync(ctx context.Context, w io.Writer, s Src, prune, dryRun bool) (SyncReport, error) {
	r := SyncReport{Source: s.Name}
	conn, ok := s.Source.(source.Connection)
	if !ok {
		return r, fmt.Errorf("%s doesn't support account sync", s.Name)
	}
	followed, err := conn.Followed(ctx)
	if err != nil {
		return r, fmt.Errorf("%s: %w", s.Name, err)
	}
	tracked, err := a.Tracked(ctx, s.Name, nil)
	if err != nil {
		return r, err
	}

	isTracked := map[string]bool{}
	for _, m := range tracked {
		isTracked[m.MangaID] = true
	}
	isFollowed := map[string]bool{}
	for _, m := range followed {
		isFollowed[m.ID] = true
		if isTracked[m.ID] {
			continue
		}
		fmt.Fprintln(w, ui.Line("+ ", m.Title, ""))
		if other, _ := a.DirOwner(ctx, m.Title); other != "" {
			fmt.Fprintln(w, ui.Line("  ! directory shared with ", other, "; their chapters will mix"))
		}
		if !dryRun {
			if _, err := a.Track(ctx, s, m, TrackOpts{}); err != nil {
				fmt.Fprintf(w, "  ✗ %v\n", err)
				r.Errors = append(r.Errors, fmt.Sprintf("%s: %v", m.Title, err))
				continue
			}
		}
		r.Tracked = append(r.Tracked, m.Title)
	}

	if prune {
		for _, m := range tracked {
			if isFollowed[m.MangaID] {
				continue
			}
			fmt.Fprintln(w, ui.Line("- ", m.Title, ""))
			if !dryRun {
				if err := a.Untrack(ctx, []*store.Manga{m}); err != nil {
					r.Errors = append(r.Errors, err.Error())
					continue
				}
			}
			r.Untracked = append(r.Untracked, m.Title)
		}
	}
	return r, nil
}
