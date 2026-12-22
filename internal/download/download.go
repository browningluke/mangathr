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
	"github.com/browningluke/mangathr/v3/internal/httpx"
	"github.com/browningluke/mangathr/v3/internal/metadata"
	"github.com/browningluke/mangathr/v3/internal/source"
)

// ErrExists means the chapter is already on disk.
var ErrExists = errors.New("already downloaded")

type Downloader struct {
	cfg   config.Download
	agent *metadata.Agent // nil = no metadata
	http  *httpx.Client
}

func New(cfg config.Download) (*Downloader, error) {
	a, err := metadata.Get(cfg.Metadata.Agent)
	if err != nil {
		return nil, err
	}
	return &Downloader{cfg: cfg, agent: a, http: httpx.New(0, cfg.Retries)}, nil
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

func (j Job) name() string {
	return Name(j.Template, j.Source, j.Series, j.Chapter) + unsafeRe.ReplaceAllString(j.Suffix, "")
}

// Path returns where the job's chapter is written.
func (d *Downloader) Path(j Job) string {
	p := filepath.Join(j.Dir, j.name())
	if d.cfg.Format == "cbz" {
		p += ".cbz"
	}
	return p
}

// Chapter fetches pages and writes j's chapter, returning its path. progress
// (may be nil) is called once per finished page.
func (d *Downloader) Chapter(ctx context.Context, pages []source.Page, j Job, progress func()) (string, error) {
	final := d.Path(j)
	if _, err := os.Stat(final); err == nil {
		return final, ErrExists
	}
	if len(pages) == 0 {
		return "", errors.New("chapter has no pages")
	}
	if err := os.MkdirAll(j.Dir, 0o755); err != nil {
		return "", err
	}

	part := final + ".part"
	w, err := d.open(part)
	if err != nil {
		return "", err
	}
	err = d.write(ctx, w, pages, j, progress)
	if cerr := w.close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(part, final)
	}
	if err != nil {
		if d.cfg.CleanupOnError || ctx.Err() != nil {
			os.RemoveAll(part)
		}
		return "", err
	}

	if d.agent != nil && d.cfg.Metadata.Location != "internal" {
		b, err := d.render(j, len(pages))
		if err == nil {
			err = os.WriteFile(filepath.Join(j.Dir, j.name()+d.agent.Ext), b, 0o644)
		}
		if err != nil {
			return final, fmt.Errorf("external metadata: %w", err)
		}
	}
	return final, nil
}

func (d *Downloader) render(j Job, pages int) ([]byte, error) {
	return d.agent.Render(metadata.Info{Series: j.Series, Source: j.Source, Chapter: j.Chapter, Pages: pages})
}

func (d *Downloader) write(ctx context.Context, w writer, pages []source.Page, j Job, progress func()) error {
	if d.agent != nil && d.cfg.Metadata.Location != "external" {
		b, err := d.render(j, len(pages))
		if err != nil {
			return err
		}
		if err := w.add(d.agent.File, b); err != nil {
			return err
		}
	}

	width := len(strconv.Itoa(len(pages)))
	var mu sync.Mutex // progress is called from page goroutines; serialise it for the caller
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
			b, err := d.http.Get(ctx, p.URL, nil)
			if err != nil {
				return fmt.Errorf("page %d: %w", i+1, err)
			}
			if p.Decode != nil {
				if b, err = p.Decode(b); err != nil {
					return fmt.Errorf("page %d: %w", i+1, err)
				}
			}
			name := fmt.Sprintf("%0*d%s", width, i+1, ext(b))
			if err := w.add(name, b); err != nil {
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
	return g.Wait()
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

// writer abstracts cbz vs directory output. add must be safe for concurrent use.
type writer interface {
	add(name string, b []byte) error
	close() error
}

func (d *Downloader) open(part string) (writer, error) {
	os.RemoveAll(part) // stale from an interrupted run
	if d.cfg.Format == "dir" {
		return dirWriter(part), os.MkdirAll(part, 0o755)
	}
	f, err := os.Create(part)
	if err != nil {
		return nil, err
	}
	return &zipWriter{f: f, z: zip.NewWriter(f)}, nil
}

type dirWriter string

func (d dirWriter) add(name string, b []byte) error {
	return os.WriteFile(filepath.Join(string(d), name), b, 0o644)
}
func (dirWriter) close() error { return nil }

type zipWriter struct {
	mu sync.Mutex
	f  *os.File
	z  *zip.Writer
}

func (z *zipWriter) add(name string, b []byte) error {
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

func (z *zipWriter) close() error {
	return errors.Join(z.z.Close(), z.f.Close())
}
