package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/browningluke/mangathr/v3/internal/download"
	"github.com/browningluke/mangathr/v3/internal/source"
	"github.com/browningluke/mangathr/v3/internal/store"
)

type TrackOpts struct {
	Dir              string   // directory under download.updatePath; default: cleaned title
	Include, Exclude []string // per-manga group filters
	From             *float64 // backfill: chapters >= From are left for the next update
	All              bool     // backfill everything
}

// Track starts tracking m. By default every current chapter is marked as seen,
// so update only fetches chapters released from now on.
func (a *App) Track(ctx context.Context, s Src, m source.Manga, o TrackOpts) (*store.Manga, error) {
	if t, ok := s.Source.(source.Trackable); ok && !t.CanTrack(m) {
		return nil, fmt.Errorf("%s can't track %s (one-off galleries only support download)", s.Name, m.ID)
	}
	db, err := a.DB(ctx)
	if err != nil {
		return nil, err
	}
	if existing, err := db.Find(ctx, s.Display, m.ID); err != nil {
		return nil, err
	} else if existing != nil {
		return nil, fmt.Errorf("%q is already tracked", existing.Title)
	}

	chs, err := s.Chapters(ctx, m)
	if err != nil {
		return nil, err
	}
	var seen []store.Seen
	for _, c := range chs {
		if o.All || (o.From != nil && c.Sort >= *o.From) {
			continue
		}
		seen = append(seen, store.Seen{ID: c.ID, Num: c.Num, Title: c.Title})
	}

	dir := o.Dir
	if dir == "" {
		dir = m.Title
	}
	dir = download.Clean(dir)
	return db.Track(ctx, store.Manga{
		MangaID: m.ID, Source: s.Display, Title: m.Title, Mapping: dir,
		FilteredGroups: o.Include, ExcludedGroups: o.Exclude,
	}, seen)
}

// DirOwner returns the title of a tracked manga already using dir (cleaned, as
// track stores it; compared case-insensitively for macOS), or "". Two manga in
// one directory mix their chapters, so track and sync warn about it.
func (a *App) DirOwner(ctx context.Context, dir string) (string, error) {
	db, err := a.DB(ctx)
	if err != nil {
		return "", err
	}
	all, err := db.List(ctx)
	if err != nil {
		return "", err
	}
	dir = download.Clean(dir)
	for _, m := range all {
		if strings.EqualFold(m.Mapping, dir) {
			return m.Title, nil
		}
	}
	return "", nil
}

// Tracked returns tracked manga matching any of queries (exact ID, or title
// containing the query, case-insensitive) and source (if set). No queries = all.
func (a *App) Tracked(ctx context.Context, src string, queries []string) ([]*store.Manga, error) {
	db, err := a.DB(ctx)
	if err != nil {
		return nil, err
	}
	all, err := db.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []*store.Manga
	for _, m := range all {
		if src != "" && !sameSource(m.Source, src) {
			continue
		}
		if len(queries) == 0 || matches(m, queries) {
			out = append(out, m)
		}
	}
	return out, nil
}

func sameSource(stored, want string) bool {
	info, err := source.Find(want)
	return err == nil && strings.EqualFold(stored, info.Display)
}

func matches(m *store.Manga, queries []string) bool {
	for _, q := range queries {
		if m.MangaID == q || strings.Contains(strings.ToLower(m.Title), strings.ToLower(q)) {
			return true
		}
	}
	return false
}

func (a *App) Untrack(ctx context.Context, ms []*store.Manga) error {
	db, err := a.DB(ctx)
	if err != nil {
		return err
	}
	for _, m := range ms {
		if err := db.Untrack(ctx, m); err != nil {
			return fmt.Errorf("untrack %q: %w", m.Title, err)
		}
	}
	return nil
}
