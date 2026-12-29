// Package download writes one chapter to disk: fetch pages concurrently, write
// them (plus metadata) into a .part cbz or directory, then rename into place.
package download

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/browningluke/mangathr/v3/internal/config"
	"github.com/browningluke/mangathr/v3/internal/convert"
	"github.com/browningluke/mangathr/v3/internal/httpx"
	"github.com/browningluke/mangathr/v3/internal/metadata"
	"github.com/browningluke/mangathr/v3/internal/source"
)

// ErrExists means the chapter is already on disk.
var ErrExists = errors.New("already downloaded")

type Downloader struct {
	cfg   config.Download
	agent *metadata.Agent    // nil = no metadata
	conv  *convert.Converter // nil = store pages as downloaded
	http  *httpx.Client
}

// New builds a downloader. conv (may be nil) is shared so its worker cap holds process-wide.
func New(cfg config.Download, conv *convert.Converter) (*Downloader, error) {
	a, err := metadata.Get(cfg.Metadata.Agent)
	if err != nil {
		return nil, err
	}
	return &Downloader{cfg: cfg, agent: a, conv: conv, http: httpx.New(0, cfg.Retries)}, nil
}

// Job is one chapter to download.
type Job struct {
	Dir      string // series directory
	Template string // filename template (already resolved: source override or global)
	Source   string // display name
	Series   string
	Chapter  source.Chapter
	Suffix   string // appended to the name to disambiguate chapters that render identically
}

func (j Job) name(converted string) string {
	return Name(j.Template, j.Source, j.Series, j.Chapter, converted) + unsafeRe.ReplaceAllString(j.Suffix, "")
}

// Path returns where the job's chapter is written if no page gets converted.
func (d *Downloader) Path(j Job) string { return d.path(j, "") }

func (d *Downloader) path(j Job, converted string) string {
	p := filepath.Join(j.Dir, j.name(converted))
	if d.cfg.Format == "cbz" {
		p += ".cbz"
	}
	return p
}

// Existing returns where j's chapter already is on disk, under its plain or its
// converted name ({converted} in the template), or the name convert --rename
// gives it (the {converted} block after any suffix), or "".
func (d *Downloader) Existing(j Job) string {
	tag := d.conv.Tag()
	ps := []string{d.path(j, ""), d.path(j, tag)}
	if b := ConvertedBlock(j.Template, tag); b != "" {
		p := filepath.Join(j.Dir, Tagged(j.name(""), b))
		if d.cfg.Format == "cbz" {
			p += ".cbz"
		}
		ps = append(ps, p)
	}
	for _, p := range ps {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// Chapter fetches pages and writes j's chapter, returning its path and page
// size stats. progress (may be nil) is called once per finished page.
func (d *Downloader) Chapter(ctx context.Context, pages []source.Page, j Job, progress func()) (string, convert.Stats, error) {
	var st convert.Stats
	if p := d.Existing(j); p != "" {
		return p, st, ErrExists
	}
	if len(pages) == 0 {
		return "", st, errors.New("chapter has no pages")
	}
	if err := os.MkdirAll(j.Dir, 0o755); err != nil {
		return "", st, err
	}

	part := d.Path(j) + ".part"
	w, err := OpenWriter(part, d.cfg.Format)
	if err != nil {
		return "", st, err
	}
	st, err = d.write(ctx, w, pages, j, progress)
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	tag := "" // the name can only be chosen once we know whether any page was converted
	if st.Converted > 0 {
		tag = d.conv.Tag()
	}
	final := d.path(j, tag)
	if err == nil {
		err = os.Rename(part, final)
	}
	if err != nil {
		if d.cfg.CleanupOnError || ctx.Err() != nil {
			os.RemoveAll(part)
		}
		return "", st, err
	}

	if d.agent != nil && d.cfg.Metadata.Location != "internal" {
		b, err := d.render(j, len(pages))
		if err == nil {
			err = os.WriteFile(filepath.Join(j.Dir, j.name(tag)+d.agent.Ext), b, 0o644)
		}
		if err != nil {
			return final, st, fmt.Errorf("external metadata: %w", err)
		}
	}
	return final, st, nil
}

func (d *Downloader) render(j Job, pages int) ([]byte, error) {
	return d.agent.Render(metadata.Info{Series: j.Series, Source: j.Source, Chapter: j.Chapter, Pages: pages})
}

func (d *Downloader) write(ctx context.Context, w Writer, pages []source.Page, j Job, progress func()) (convert.Stats, error) {
	var total convert.Stats
	if d.agent != nil && d.cfg.Metadata.Location != "external" {
		b, err := d.render(j, len(pages))
		if err != nil {
			return total, err
		}
		if err := w.Add(d.agent.File, b); err != nil {
			return total, err
		}
	}

	width := len(strconv.Itoa(len(pages)))
	var mu sync.Mutex // guards total and progress, which page goroutines share
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(d.cfg.Pages)
	for i, p := range pages {
		g.Go(func() error {
			if d.cfg.PageDelay > 0 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(d.cfg.PageDelay):
				}
			}
			var b []byte
			var err error
			if p.Fetch != nil {
				b, err = p.Fetch(ctx, d.http.Retries)
			} else {
				b, err = d.http.Get(ctx, p.URL, nil)
			}
			if err != nil {
				return fmt.Errorf("page %d: %w", i+1, err)
			}
			if p.Decode != nil {
				if b, err = p.Decode(b); err != nil {
					return fmt.Errorf("page %d: %w", i+1, err)
				}
			}
			name := fmt.Sprintf("%0*d%s", width, i+1, ext(b))
			name, b, st, err := d.page(ctx, name, b)
			mu.Lock()
			total.Add(st)
			mu.Unlock()
			if err != nil {
				return fmt.Errorf("page %d: %w", i+1, err)
			}
			if err := w.Add(name, b); err != nil {
				return err
			}
			if progress != nil {
				mu.Lock()
				progress()
				mu.Unlock()
			}
			return nil
		})
	}
	err := g.Wait()
	return total, err
}

func (d *Downloader) page(ctx context.Context, name string, b []byte) (string, []byte, convert.Stats, error) {
	if d.conv == nil {
		return name, b, convert.Stats{Pages: 1, Before: int64(len(b)), After: int64(len(b))}, nil
	}
	return d.conv.Page(ctx, name, b)
}

func ext(b []byte) string {
	switch http.DetectContentType(b) {
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/bmp":
		return ".bmp"
	}
	return ".jpg"
}

// Writer is a chapter being written: a cbz or a directory. Add is safe for concurrent use.
type Writer interface {
	Add(name string, b []byte) error
	Close() error
}

// OpenWriter starts a chapter at path (format "cbz" or "dir"), replacing any stale one.
func OpenWriter(path, format string) (Writer, error) {
	os.RemoveAll(path) // stale from an interrupted run
	if format == "dir" {
		return dirWriter(path), os.MkdirAll(path, 0o755)
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	return &zipWriter{f: f, z: zip.NewWriter(f)}, nil
}

type dirWriter string

func (d dirWriter) Add(name string, b []byte) error {
	return os.WriteFile(filepath.Join(string(d), name), b, 0o644)
}
func (dirWriter) Close() error { return nil }

type zipWriter struct {
	mu sync.Mutex
	f  *os.File
	z  *zip.Writer
}

func (z *zipWriter) Add(name string, b []byte) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	// Images are already compressed; Store avoids wasting CPU.
	w, err := z.z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: time.Now()})
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

func (z *zipWriter) Close() error {
	return errors.Join(z.z.Close(), z.f.Close())
}
