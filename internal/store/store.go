// Package store is a thin wrapper over the ent client: open/migrate the
// database and the handful of queries mangathr needs.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/lib/pq"
	_ "modernc.org/sqlite"

	"github.com/browningluke/mangathr/v3/ent"
	"github.com/browningluke/mangathr/v3/ent/chapter"
	"github.com/browningluke/mangathr/v3/ent/manga"
	"github.com/browningluke/mangathr/v3/internal/config"
)

type Store struct {
	c    *ent.Client
	db   *sql.DB
	cfg  config.Database
	lock io.Closer // held by Lock until Close
}

// Manga is a tracked series row. Its chapters aren't loaded; see SeenIDs.
type Manga = ent.Manga

// Seen is a chapter recorded as already downloaded.
type Seen struct{ ID, Num, Title string }

func Open(ctx context.Context, cfg config.Database) (*Store, error) {
	var (
		db      *sql.DB
		d       string
		err     error
		migrate = cfg.AutoMigrate
	)
	switch cfg.Driver {
	case "sqlite":
		if err := os.MkdirAll(filepath.Dir(cfg.SQLite.Path), 0o755); err != nil {
			return nil, err
		}
		if _, err := os.Stat(cfg.SQLite.Path); errors.Is(err, os.ErrNotExist) {
			// A wrong path silently starts over (re-downloading everything), so say so.
			slog.Warn("creating new database", "path", cfg.SQLite.Path)
		}
		d = dialect.SQLite
		db, err = sql.Open("sqlite", "file:"+cfg.SQLite.Path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
		if err != nil {
			return nil, err
		}
		// ponytail: one connection serialises writes; fine for a CLI, avoids SQLITE_BUSY under -j.
		db.SetMaxOpenConns(1)
		migrate = true // additive + idempotent; a fresh file needs it anyway
	case "postgres":
		p := cfg.Postgres
		if p.CreateDatabase {
			if err := createDatabase(ctx, p); err != nil {
				return nil, fmt.Errorf("create database: %w", err)
			}
		}
		d = dialect.Postgres
		db, err = sql.Open("postgres", pgDSN(p, p.DBName))
	default:
		return nil, fmt.Errorf("unknown database driver %q", cfg.Driver)
	}
	if err != nil {
		return nil, err
	}

	c := ent.NewClient(ent.Driver(entsql.OpenDB(d, db)))
	if migrate {
		slog.Debug("migrating database", "driver", cfg.Driver)
		if err := c.Schema.Create(ctx); err != nil {
			c.Close()
			return nil, hint(err)
		}
	}
	if _, err := c.Manga.Query().Count(ctx); err != nil {
		c.Close()
		return nil, hint(err)
	}
	return &Store{c: c, db: db, cfg: cfg}, nil
}

func (s *Store) Close() error {
	if s.lock != nil {
		s.lock.Close()
	}
	return s.c.Close()
}

// ErrLocked means another mangathr run holds the database lock.
var ErrLocked = errors.New("another mangathr run is using the database; try again when it finishes")

// Lock makes this process the only writer until Close, failing fast with
// ErrLocked if another run holds it. SQLite uses a flock on <path>.lock
// (released by the kernel if the process dies); Postgres a session advisory lock.
func (s *Store) Lock(ctx context.Context) error {
	if s.lock != nil {
		return nil
	}
	if s.cfg.Driver == "sqlite" {
		f, err := os.OpenFile(s.cfg.SQLite.Path+".lock", os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return err
		}
		// ponytail: flock is Unix-only; mangathr only builds for linux and darwin.
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			f.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return fmt.Errorf("%w (lock: %s)", ErrLocked, f.Name())
			}
			return err
		}
		s.lock = f
		return nil
	}
	conn, err := s.db.Conn(ctx) // the advisory lock belongs to this session, so keep it open
	if err != nil {
		return err
	}
	var ok bool
	if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", pgLockKey).Scan(&ok); err != nil {
		conn.Close()
		return err
	}
	if !ok {
		conn.Close()
		return ErrLocked
	}
	s.lock = conn
	return nil
}

const pgLockKey = 0x6d616e67 // "mang"

// pgDSN quotes each value so spaces and quotes in e.g. the password survive.
// Opts is passed through as written ("key=value ...").
func pgDSN(p config.Postgres, db string) string {
	q := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace
	return fmt.Sprintf("host='%s' port=%d user='%s' password='%s' dbname='%s' sslmode='%s' %s",
		q(p.Host), p.Port, q(p.User), q(p.Password), q(db), q(p.SSLMode), p.Opts)
}

func createDatabase(ctx context.Context, p config.Postgres) error {
	db, err := sql.Open("postgres", pgDSN(p, "postgres"))
	if err != nil {
		return err
	}
	defer db.Close()
	var exists bool
	err = db.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = $1)", p.DBName).Scan(&exists)
	if err != nil || exists {
		return err
	}
	_, err = db.ExecContext(ctx, "CREATE DATABASE "+pq.QuoteIdentifier(p.DBName))
	if pqErr, ok := err.(*pq.Error); ok && pqErr.Code == "42P04" { // created concurrently
		return nil
	}
	return err
}

func hint(err error) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "does not exist") && strings.Contains(msg, "database"):
		return fmt.Errorf("%w (create it, or set database.postgres.createDatabase: true)", err)
	case strings.Contains(msg, `relation "mangas" does not exist`):
		return fmt.Errorf("%w (database not migrated; set database.autoMigrate: true)", err)
	case strings.Contains(msg, "password authentication failed"):
		return fmt.Errorf("%w (check database.postgres credentials)", err)
	case strings.Contains(msg, "unable to open database file"):
		return fmt.Errorf("%w (check database.sqlite.path exists and is writable)", err)
	}
	return err
}

// List returns every tracked manga (without chapters).
func (s *Store) List(ctx context.Context) ([]*Manga, error) {
	return s.c.Manga.Query().Order(ent.Asc(manga.FieldTitle)).All(ctx)
}

// SeenIDs returns the chapter IDs recorded as downloaded for m.
func (s *Store) SeenIDs(ctx context.Context, m *Manga) ([]string, error) {
	return s.c.Chapter.Query().Where(chapter.HasMangaWith(manga.ID(m.ID))).
		Select(chapter.FieldChapterID).Strings(ctx)
}

// SeenCounts returns the number of seen chapters per manga row ID, in one query.
func (s *Store) SeenCounts(ctx context.Context) (map[int]int, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT manga_chapters, COUNT(*) FROM chapters WHERE manga_chapters IS NOT NULL GROUP BY manga_chapters")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]int{}
	for rows.Next() {
		var id, n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// Find returns the tracked manga, or nil if it isn't tracked. Source matches case-insensitively.
func (s *Store) Find(ctx context.Context, source, mangaID string) (*Manga, error) {
	m, err := s.c.Manga.Query().
		Where(manga.SourceEqualFold(source), manga.MangaID(mangaID)).First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	return m, err
}

// Track inserts a manga and marks seen chapters as already downloaded, atomically.
func (s *Store) Track(ctx context.Context, m Manga, seen []Seen) (*Manga, error) {
	tx, err := s.c.Tx(ctx)
	if err != nil {
		return nil, err
	}
	row, err := tx.Manga.Create().
		SetMangaID(m.MangaID).SetSource(m.Source).SetTitle(m.Title).SetMapping(m.Mapping).
		SetFilteredGroups(nonNil(m.FilteredGroups)).SetExcludedGroups(nonNil(m.ExcludedGroups)).
		SetRegisteredOn(time.Now()).Save(ctx)
	if err == nil {
		err = markSeen(ctx, tx.Client(), row, seen)
	}
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	return row, tx.Commit()
}

// MarkSeen records chapters as downloaded for m, atomically.
func (s *Store) MarkSeen(ctx context.Context, m *Manga, seen []Seen) error {
	tx, err := s.c.Tx(ctx)
	if err != nil {
		return err
	}
	if err := markSeen(ctx, tx.Client(), m, seen); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func markSeen(ctx context.Context, c *ent.Client, m *Manga, seen []Seen) error {
	if len(seen) == 0 {
		return nil
	}
	now := time.Now()
	bulk := make([]*ent.ChapterCreate, len(seen))
	for i, ch := range seen {
		bulk[i] = c.Chapter.Create().SetChapterID(ch.ID).SetNum(ch.Num).
			SetNillableTitle(nilIfEmpty(ch.Title)).SetRegisteredOn(now).SetMangaID(m.ID)
	}
	// ponytail: batches of 500 stay under SQLite's bound-variable limit.
	for len(bulk) > 0 {
		n := min(len(bulk), 500)
		if err := c.Chapter.CreateBulk(bulk[:n]...).Exec(ctx); err != nil {
			return err
		}
		bulk = bulk[n:]
	}
	return nil
}

// Untrack deletes m and its chapters.
func (s *Store) Untrack(ctx context.Context, m *Manga) error {
	tx, err := s.c.Tx(ctx)
	if err != nil {
		return err
	}
	if _, err := tx.Chapter.Delete().Where(chapter.HasMangaWith(manga.ID(m.ID))).Exec(ctx); err != nil {
		tx.Rollback()
		return err
	}
	if err := tx.Manga.DeleteOneID(m.ID).Exec(ctx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
