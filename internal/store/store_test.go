package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/browningluke/mangathr/v3/internal/config"
)

func open(t *testing.T, path string) *Store {
	t.Helper()
	cfg := config.Default().Database
	cfg.SQLite.Path = path
	s, err := Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestTrackListUntrack(t *testing.T) {
	ctx := context.Background()
	s := open(t, filepath.Join(t.TempDir(), "db.sqlite"))

	m, err := s.Track(ctx, Manga{MangaID: "abc", Source: "Mangadex", Title: "T", Mapping: "T",
		ExcludedGroups: []string{"Bad"}}, []Seen{{ID: "c1", Num: "1"}, {ID: "c2", Num: "2", Title: "Two"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSeen(ctx, m, []Seen{{ID: "c3", Num: "3"}}); err != nil {
		t.Fatal(err)
	}

	got, err := s.Find(ctx, "mangadex", "abc") // source is case-insensitive
	if err != nil || got == nil || got.ExcludedGroups[0] != "Bad" {
		t.Fatalf("find: %+v %v", got, err)
	}
	if ids, err := s.SeenIDs(ctx, got); err != nil || len(ids) != 3 {
		t.Fatalf("seen: %v %v", ids, err)
	}
	if n, err := s.SeenCounts(ctx); err != nil || len(n) != 1 || n[got.ID] != 3 {
		t.Fatalf("counts: %v %v", n, err)
	}
	if none, err := s.Find(ctx, "Cubari", "abc"); none != nil || err != nil {
		t.Fatalf("wrong source matched: %v %v", none, err)
	}

	if err := s.Untrack(ctx, got); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.List(ctx); len(all) != 0 {
		t.Fatalf("untrack left %d", len(all))
	}
}

// A v2-era database (no excluded_groups column) must open and migrate in place.
func TestOpensLegacySchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"CREATE TABLE `mangas`(`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL, `manga_id` varchar(255) NOT NULL, `source` varchar(255) NOT NULL, `title` varchar(255) NOT NULL, `mapping` varchar(255) NOT NULL, `registered_on` datetime NOT NULL, `filtered_groups` json NOT NULL)",
		"CREATE TABLE `chapters`(`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL, `chapter_id` varchar(255) NOT NULL, `num` varchar(255) NOT NULL, `title` varchar(255) NULL, `created_on` datetime NULL, `registered_on` datetime NOT NULL, `manga_chapters` integer NULL, FOREIGN KEY(`manga_chapters`) REFERENCES `mangas`(`id`) ON DELETE SET NULL)",
		"INSERT INTO mangas VALUES (1, 'uuid-1', 'Mangadex', 'Old', 'Old', '2022-08-03 00:00:00', '[]')",
		"INSERT INTO chapters VALUES (1, 'ch-1', '1', NULL, NULL, '2022-08-03 00:00:00', 1)",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s := open(t, path)
	all, err := s.List(context.Background())
	if err != nil || len(all) != 1 || all[0].MangaID != "uuid-1" {
		t.Fatalf("legacy: %+v %v", all, err)
	}
	if ids, _ := s.SeenIDs(context.Background(), all[0]); len(ids) != 1 {
		t.Fatalf("legacy chapters: %v", ids)
	}
}

func TestLock(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "db.sqlite")
	first := open(t, path)
	if err := first.Lock(ctx); err != nil {
		t.Fatal(err)
	}
	second := open(t, path)
	if err := second.Lock(ctx); !errors.Is(err, ErrLocked) {
		t.Fatalf("second run should be locked out: %v", err)
	}
	first.Close()
	if err := second.Lock(ctx); err != nil {
		t.Fatalf("lock not released on close: %v", err)
	}
}
