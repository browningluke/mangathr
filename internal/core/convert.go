package core

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sync/errgroup"

	"github.com/browningluke/mangathr/v3/internal/convert"
	"github.com/browningluke/mangathr/v3/internal/download"
)

// ConvertResult is the outcome of converting one chapter already on disk.
type ConvertResult struct {
	Path    string        `json:"path"`
	Size    convert.Stats `json:"size"`
	Skipped bool          `json:"skipped,omitempty"` // nothing to convert
	Err     string        `json:"error,omitempty"`
}

var imageExts = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true,
	".bmp": true, ".avif": true, ".jxl": true, ".heic": true, ".tif": true, ".tiff": true}

func isImage(name string) bool { return imageExts[strings.ToLower(filepath.Ext(name))] }

// Convert re-encodes the pages of chapters already on disk (cbz files and
// chapter directories, found by walking paths) with download.convert. Each
// chapter is rebuilt beside the original and swapped in only on success.
func (a *App) Convert(ctx context.Context, w io.Writer, paths []string, dryRun bool) ([]ConvertResult, error) {
	if a.Conv == nil {
		return nil, errors.New("download.convert.command is not set; see the Conversion section of the README")
	}
	if err := a.Conv.Check(); err != nil {
		return nil, err
	}
	var chapters []string
	for _, root := range paths {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if n := d.Name(); strings.HasSuffix(n, ".part") || strings.HasSuffix(n, ".old") {
				return skip(d)
			}
			if !d.IsDir() {
				if strings.EqualFold(filepath.Ext(p), ".cbz") {
					chapters = append(chapters, p)
				}
				return nil
			}
			if hasImages(p) {
				chapters = append(chapters, p)
				return fs.SkipDir
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if len(chapters) == 0 {
		return nil, errors.New("no chapters (cbz files or directories of images) found")
	}

	var out []ConvertResult
	for _, p := range chapters {
		if ctx.Err() != nil {
			out = append(out, ConvertResult{Path: p, Err: ctx.Err().Error()})
			continue
		}
		r := ConvertResult{Path: p}
		var err error
		r.Size, r.Skipped, err = a.convertChapter(ctx, p, dryRun)
		switch {
		case err != nil:
			r.Err = err.Error()
			fmt.Fprintf(w, "  ✗ %s: %v\n", p, err)
		case r.Skipped:
			fmt.Fprintf(w, "  - %s: nothing to convert\n", p)
		case dryRun:
			fmt.Fprintf(w, "  would convert %d page(s), %s: %s\n", r.Size.Converted, convert.Bytes(r.Size.Before), p)
		default:
			fmt.Fprintf(w, "  ✓ %s  %s%s\n", p, r.Size.Summary(), kept(r.Size))
		}
		out = append(out, r)
	}
	return out, nil
}

func skip(d fs.DirEntry) error {
	if d.IsDir() {
		return fs.SkipDir
	}
	return nil
}

func hasImages(dir string) bool {
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if !e.IsDir() && isImage(e.Name()) {
			return true
		}
	}
	return false
}

type entry struct {
	name string
	b    []byte
}

// convertChapter rebuilds one chapter. With dryRun, Size.Converted/Before
// count the pages that would be converted.
func (a *App) convertChapter(ctx context.Context, path string, dryRun bool) (convert.Stats, bool, error) {
	var st convert.Stats
	isDir := !strings.EqualFold(filepath.Ext(path), ".cbz")
	entries, err := readChapter(path, isDir)
	if err != nil {
		return st, false, err
	}
	want := 0
	for _, e := range entries {
		if a.Conv.Wants(e.name) && isImage(e.name) {
			want++
			if dryRun {
				st.Converted++
				st.Before += int64(len(e.b))
			}
		}
	}
	if want == 0 {
		return st, true, nil
	}
	if dryRun {
		return st, false, nil
	}

	format := "cbz"
	if isDir {
		format = "dir"
	}
	part := path + ".part"
	wr, err := download.OpenWriter(part, format)
	if err != nil {
		return st, false, err
	}
	var mu sync.Mutex
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(a.Cfg.Download.Convert.Workers) // Conv caps encoders; this bounds goroutines
	for _, e := range entries {
		if !isImage(e.name) { // ComicInfo.xml, metadata.json…: copy as-is
			if err := wr.Add(e.name, e.b); err != nil {
				g.Wait()
				return st, false, errors.Join(err, wr.Close(), os.RemoveAll(part))
			}
			continue
		}
		g.Go(func() error {
			name, b, s, err := a.Conv.Page(gctx, e.name, e.b)
			mu.Lock()
			st.Add(s)
			mu.Unlock()
			if err != nil {
				return err
			}
			return wr.Add(name, b)
		})
	}
	err = errors.Join(g.Wait(), wr.Close())
	if err == nil {
		err = swap(part, path, isDir)
	}
	if err != nil {
		os.RemoveAll(part)
	}
	return st, false, err
}

func readChapter(path string, isDir bool) ([]entry, error) {
	var out []entry
	if isDir {
		ents, err := os.ReadDir(path)
		if err != nil {
			return nil, err
		}
		for _, e := range ents {
			if e.IsDir() {
				continue
			}
			b, err := os.ReadFile(filepath.Join(path, e.Name()))
			if err != nil {
				return nil, err
			}
			out = append(out, entry{e.Name(), b})
		}
		return out, nil
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		out = append(out, entry{f.Name, b})
	}
	return out, nil
}

// swap replaces path with part. A file is a single rename; a directory goes
// path → path.old, part → path, then path.old is removed.
func swap(part, path string, isDir bool) error {
	if !isDir {
		return os.Rename(part, path)
	}
	old := path + ".old"
	os.RemoveAll(old)
	if err := os.Rename(path, old); err != nil {
		return err
	}
	if err := os.Rename(part, path); err != nil {
		return errors.Join(err, os.Rename(old, path))
	}
	return os.RemoveAll(old)
}
