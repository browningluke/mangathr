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
	"github.com/browningluke/mangathr/v3/internal/metadata"
	"github.com/browningluke/mangathr/v3/internal/ui"
)

// ConvertOpts are mangathr convert's flags.
type ConvertOpts struct {
	DryRun         bool // count what would be converted; change nothing
	Rename         bool // append the template's {converted} block (see Convert)
	FollowSymlinks bool // search symlinked folders and convert symlinked cbz files at their target
}

// ConvertResult is the outcome of converting one chapter already on disk.
type ConvertResult struct {
	Path    string        `json:"path"`
	Renamed string        `json:"renamed,omitempty"` // new path, with --rename
	Size    convert.Stats `json:"size"`
	Skipped bool          `json:"skipped,omitempty"` // nothing to convert
	Err     string        `json:"error,omitempty"`
}

var imageExts = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true,
	".bmp": true, ".avif": true, ".jxl": true, ".heic": true, ".tif": true, ".tiff": true}

func isImage(name string) bool { return imageExts[strings.ToLower(filepath.Ext(name))] }

// Convert re-encodes the pages of chapters already on disk (cbz files and
// chapter directories, found by walking paths) with download.convert. Each
// chapter is rebuilt beside the original and swapped in only on success. With
// rename, every chapter that ends up with at least one page in the target format
// (converted now or earlier) gets download.template's {converted} block appended
// to its name (e.g. " (jxl)"), unless it already ends with it.
//
// Paths given are always resolved; symlinks found while searching them are
// skipped unless o.FollowSymlinks.
func (a *App) Convert(ctx context.Context, w io.Writer, paths []string, o ConvertOpts) ([]ConvertResult, error) {
	dryRun, rename := o.DryRun, o.Rename
	if a.Conv == nil {
		return nil, errors.New("download.convert.command is not set; see the Conversion section of the README")
	}
	var tag string
	if rename {
		if tag = download.ConvertedBlock(a.Cfg.Download.Template, a.Conv.Tag()); tag == "" {
			return nil, errors.New("--rename appends download.template's {converted} block, but the template has none " +
				`(e.g. add {converted: (<.>)})`)
		}
	}
	if err := a.Conv.Check(); err != nil {
		return nil, err
	}
	chapters, err := findChapters(w, paths, o.FollowSymlinks, dryRun)
	if err != nil {
		return nil, err
	}
	if len(chapters) == 0 {
		return nil, errors.New("no chapters (cbz files or directories of images) found")
	}

	var out []ConvertResult
	lastDir := ""
	for _, p := range chapters {
		if dir := filepath.Dir(p); dir != lastDir { // chapters are grouped under their folder
			fmt.Fprintln(w, ui.PathLine("", displayDir(dir)+string(filepath.Separator), ""))
			lastDir = dir
		}
		name := filepath.Base(p)
		if ctx.Err() != nil {
			out = append(out, ConvertResult{Path: p, Err: ctx.Err().Error()})
			continue
		}
		r := ConvertResult{Path: p}
		var err error
		var hasTarget bool
		r.Size, r.Skipped, hasTarget, err = a.convertChapter(ctx, p, dryRun)
		if err == nil && tag != "" && hasTarget {
			r.Renamed, err = a.renameConverted(p, tag, dryRun)
		}
		switch {
		case err != nil:
			r.Err = err.Error()
			failLine(w, name, err)
		case r.Skipped:
			fmt.Fprintln(w, ui.Line("  - ", name, "  (nothing to convert)"))
		case dryRun:
			fmt.Fprintln(w, ui.Line(fmt.Sprintf("  would convert %4d page(s), %8s  ", r.Size.Converted, convert.Bytes(r.Size.Before)), name, ""))
		case r.Size.Converted == 0:
			fmt.Fprintln(w, ui.Line("  - ", name, "  (kept original)"))
		default:
			okLine(w, name, &r.Size)
		}
		if r.Renamed != "" && err == nil {
			fmt.Fprintln(w, ui.Line("    → ", filepath.Base(r.Renamed), ""))
		}
		out = append(out, r)
	}
	return out, nil
}

// renameConverted appends tag to the chapter's name (before .cbz; see
// download.Tagged), and to the name of its external metadata file if there is
// one. Returns the new path, or "" when the name already has tag (see
// download.HasTag). Never overwrites.
func (a *App) renameConverted(path, tag string, dryRun bool) (string, error) {
	dir, base := filepath.Split(path)
	ext := ""
	if strings.EqualFold(filepath.Ext(base), ".cbz") {
		ext = filepath.Ext(base)
	}
	stem := strings.TrimSuffix(base, ext)
	if download.HasTag(stem, tag) {
		return "", nil
	}
	newStem := download.Tagged(stem, tag)
	to := filepath.Join(dir, newStem+ext)
	if _, err := os.Lstat(to); err == nil {
		return "", fmt.Errorf("rename: %s already exists", filepath.Base(to))
	}
	if dryRun {
		return to, nil
	}
	if err := os.Rename(path, to); err != nil {
		return "", err
	}
	if ag, _ := metadata.Get(a.Cfg.Download.Metadata.Agent); ag != nil {
		side := filepath.Join(dir, stem+ag.Ext)
		if _, err := os.Stat(side); err == nil {
			if err := os.Rename(side, filepath.Join(dir, newStem+ag.Ext)); err != nil {
				return to, fmt.Errorf("renamed chapter, but not its metadata file: %w", err)
			}
		}
	}
	return to, nil
}

// findChapters returns the cbz files and chapter directories (see isChapterDir)
// under paths. A chapter directory stranded as <name>.old beside <name>.part by
// an interrupted swap is renamed back first (on dry run, only reported). Folders
// with images that aren't chapters because of a subfolder are reported to w.
// Each path is resolved first. Symlinks met while walking are skipped, or with
// follow, resolved: folders are walked once each (so cycles end) and chapters
// are returned by their real path, once.
func findChapters(w io.Writer, paths []string, follow, dryRun bool) ([]string, error) {
	var out []string
	walked, found := map[string]bool{}, map[string]bool{} // real paths
	var walk func(root string) error
	walk = func(root string) error {
		abs, err := filepath.Abs(root) // so "." gets a real name for display and --rename
		if err != nil {
			return err
		}
		real, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return err
		}
		if walked[real] {
			return nil
		}
		walked[real] = true
		return filepath.WalkDir(real, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			add := func(p string) {
				if !found[p] {
					found[p] = true
					out = append(out, p)
				}
			}
			if n := d.Name(); p != real && (strings.HasSuffix(n, ".part") || strings.HasSuffix(n, ".old")) { // a path given is searched whatever its name
				if orig, ok := stranded(p, d); ok {
					if dryRun {
						fmt.Fprintln(w, ui.PathLine("would restore ", displayDir(orig), " from .old"))
						return fs.SkipDir
					}
					if err := os.Rename(p, orig); err != nil {
						return err
					}
					fmt.Fprintln(w, ui.PathLine("restored ", displayDir(orig), " from .old"))
					add(orig) // its .part is rebuilt
				}
				return skip(d)
			}
			if d.Type()&fs.ModeSymlink != 0 {
				if !follow {
					return nil
				}
				if err := walk(p); err != nil && !errors.Is(err, fs.ErrNotExist) { // dangling links are ignored
					return err
				}
				return nil
			}
			if !d.IsDir() {
				if strings.EqualFold(filepath.Ext(p), ".cbz") {
					add(p)
				}
				return nil
			}
			images, subs := isChapterDir(p)
			if images > 0 && len(subs) == 0 {
				add(p)
				return fs.SkipDir
			}
			for _, sub := range subs { // a series folder's chapter folders are expected; anything else isn't
				if n, ss := isChapterDir(filepath.Join(p, sub)); n == 0 || len(ss) > 0 {
					fmt.Fprintln(w, ui.PathLine(fmt.Sprintf("left %d loose image(s) in ", images), displayDir(p), ": has subfolder "+sub))
					break
				}
			}
			return nil
		})
	}
	for _, root := range paths {
		if err := walk(root); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// displayDir shows dir relative to the working directory when it's inside it.
func displayDir(dir string) string {
	wd, err := os.Getwd()
	if err != nil {
		return dir
	}
	if wd, err = filepath.EvalSymlinks(wd); err != nil { // chapter paths are resolved too
		return dir
	}
	if rel, err := filepath.Rel(wd, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return rel
	}
	return dir
}

// stranded reports whether p is a chapter directory left as <orig>.old by a
// swap that was killed between its renames: <orig>.part exists, <orig> doesn't.
func stranded(p string, d fs.DirEntry) (orig string, ok bool) {
	orig = strings.TrimSuffix(p, ".old")
	if !d.IsDir() || orig == p {
		return "", false
	}
	if _, err := os.Lstat(orig); !errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	if _, err := os.Lstat(orig + ".part"); err != nil {
		return "", false
	}
	n, subs := isChapterDir(p)
	return orig, n > 0 && len(subs) == 0
}

func skip(d fs.DirEntry) error {
	if d.IsDir() {
		return fs.SkipDir
	}
	return nil
}

// isChapterDir counts the images directly in dir and lists its subfolders
// (other than OS caches; see osFolders). dir is a chapter of loose images when
// it has images and no cbz files or subfolders. A folder holding cbz files or
// folders is a series or library folder, even with a cover.jpg beside its
// chapters; its loose images are left alone, since a chapter is rebuilt flat and
// would lose its subfolders. A folder with cbz files reports no images.
func isChapterDir(dir string) (images int, subs []string) {
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		switch {
		case strings.EqualFold(filepath.Ext(e.Name()), ".cbz"):
			return 0, nil
		case e.IsDir():
			if !osFolders[e.Name()] {
				subs = append(subs, e.Name())
			}
		case isImage(e.Name()):
			images++
		}
	}
	if images == 0 {
		return 0, nil
	}
	return images, subs
}

// osFolders are caches the OS or a NAS adds inside folders: they don't stop a
// folder being a chapter, and aren't kept when it's rebuilt.
var osFolders = map[string]bool{"@eaDir": true, ".thumbnails": true, ".@__thumb": true}

// entry is one file of a chapter. Its bytes are read only when needed, so a
// chapter is never held in memory whole: at most `workers` pages are in flight.
type entry struct {
	name string
	size int64
	read func() ([]byte, error)
}

// convertChapter rebuilds one chapter. With dryRun, Size.Converted/Before
// count the pages that would be converted. hasTarget reports whether the chapter
// has (or, on dry run, would likely have) a page in the target format afterwards.
func (a *App) convertChapter(ctx context.Context, path string, dryRun bool) (st convert.Stats, skipped, hasTarget bool, err error) {
	isDir := !strings.EqualFold(filepath.Ext(path), ".cbz")
	entries, closeSrc, err := openChapter(path, isDir)
	if err != nil {
		return st, false, false, err
	}
	defer closeSrc()
	want, have := 0, 0
	for _, e := range entries {
		if strings.EqualFold(strings.TrimPrefix(filepath.Ext(e.name), "."), a.Conv.Tag()) {
			have++ // converted earlier
		}
		if a.Conv.Wants(e.name) && isImage(e.name) {
			want++
			if dryRun {
				st.Converted++
				st.Before += e.size
			}
		}
	}
	if want == 0 {
		return st, true, have > 0, nil
	}
	// ponytail: pages kept by keep: smaller are re-encoded on every run; recording them would need a sidecar.
	if dryRun {
		return st, false, true, nil // ponytail: assumes some page will shrink; the real run decides
	}

	format := "cbz"
	if isDir {
		format = "dir"
	}
	part := path + ".part"
	wr, err := download.OpenWriter(part, format)
	if err != nil {
		return st, false, false, err
	}
	var mu sync.Mutex
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(a.Cfg.Download.Convert.Workers) // also bounds pages read at once
	for _, e := range entries {
		g.Go(func() error {
			if err := gctx.Err(); err != nil { // another page failed: don't read more
				return err
			}
			b, err := e.read()
			if err != nil {
				return fmt.Errorf("%s: %w", e.name, err)
			}
			if !isImage(e.name) { // ComicInfo.xml, metadata.json…: copy as-is
				return wr.Add(e.name, b)
			}
			name, out, s, err := a.Conv.Page(gctx, e.name, b)
			mu.Lock()
			st.Add(s)
			mu.Unlock()
			if err != nil {
				return err
			}
			return wr.Add(name, out)
		})
	}
	err = errors.Join(g.Wait(), wr.Close())
	if cerr := closeSrc(); err == nil {
		err = cerr // close before swapping: the original is renamed over
	}
	if err == nil && st.Converted > 0 { // every page kept (keep: smaller, keep_original): leave the original alone
		err = swap(part, path, isDir)
	} else {
		os.RemoveAll(part)
	}
	return st, false, have > 0 || st.Converted > 0, err
}

// openChapter lists a chapter's files without reading them. release frees the
// cbz; it's safe to call more than once.
func openChapter(path string, isDir bool) (entries []entry, release func() error, err error) {
	if isDir {
		ents, err := os.ReadDir(path)
		if err != nil {
			return nil, nil, err
		}
		for _, e := range ents {
			info, err := e.Info()
			if err != nil {
				return nil, nil, err
			}
			if info.IsDir() && osFolders[e.Name()] {
				continue
			}
			if info.IsDir() { // never rebuild (and so delete) a folder we can't copy whole
				return nil, nil, fmt.Errorf("%s: has a subfolder (%s)", filepath.Base(path), e.Name())
			}
			p := filepath.Join(path, e.Name())
			entries = append(entries, entry{e.Name(), info.Size(), func() ([]byte, error) { return os.ReadFile(p) }})
		}
		return entries, func() error { return nil }, nil
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		return nil, nil, err
	}
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		entries = append(entries, entry{f.Name, int64(f.UncompressedSize64), func() ([]byte, error) {
			rc, err := f.Open() // zip entries can be opened concurrently
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(rc)
		}})
	}
	return entries, sync.OnceValue(z.Close), nil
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
