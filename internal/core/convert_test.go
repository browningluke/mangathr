package core

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/browningluke/mangathr/v3/internal/source"
)

// encoder sets download.convert to a shell one-liner ($0 = in, $1 = out).
func encoder(script string) []string {
	return []string{"download.convert.command=sh", `download.convert.args=[-c, '` + script + `', "{in}", "{out}"]`}
}

const halve = `head -c 4 "$0" > "$1"`

func TestUpdateConverts(t *testing.T) {
	ctx := context.Background()
	a, dir := newApp(t, "  []", encoder(halve)...)
	s, _ := a.Source("fake")
	fake.chs = []source.Chapter{ch("1", 1, "A")}
	if _, err := a.Track(ctx, s, source.Manga{ID: "m1", Title: "Conv"}, TrackOpts{All: true}); err != nil {
		t.Fatal(err)
	}
	ms, _ := a.Tracked(ctx, "", nil)
	r := a.Update(ctx, ms, 1, false)[0]
	if r.Failed() || r.Results[0].Size == nil || r.Results[0].Size.Converted != 2 || r.Results[0].Size.Before != 16 || r.Results[0].Size.After != 8 {
		t.Fatalf("%+v %+v", r, r.Results[0].Size)
	}
	if names := zipNames(t, filepath.Join(dir, "dl", "Conv", "001 - Chapter 1 [A] (jxl).cbz")); !slices.Contains(names, "1.jxl") {
		t.Fatalf("pages not converted: %v", names)
	}
}

func writeCBZ(t *testing.T, path string, files map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, n := range slices.Sorted(maps.Keys(files)) {
		w, _ := z.Create(n)
		io.WriteString(w, files[n])
	}
	z.Close()
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, buf.Bytes(), 0o644)
}

func zipNames(t *testing.T, path string) []string {
	t.Helper()
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var names []string
	for _, f := range z.File {
		names = append(names, f.Name)
	}
	slices.Sort(names)
	return names
}

func TestConvertBacklog(t *testing.T) {
	ctx := context.Background()
	files := map[string]string{"ComicInfo.xml": "<ComicInfo/>", "01.jpg": "jpegjpeg", "02.jpg": "jpegjpeg", "03.jxl": "already"}
	root := t.TempDir()
	cbz := filepath.Join(root, "Series", "001.cbz")
	writeCBZ(t, cbz, files)
	chdir := filepath.Join(root, "Series", "002")
	os.MkdirAll(chdir, 0o755)
	os.WriteFile(filepath.Join(chdir, "01.png"), []byte("pngpngpng"), 0o644)

	// A failing encoder leaves everything byte-identical.
	bad, _ := newApp(t, "  []", encoder(`exit 1`)...)
	orig, _ := os.ReadFile(cbz)
	rs, err := bad.Convert(ctx, io.Discard, []string{root}, ConvertOpts{})
	if err != nil || len(rs) != 2 || rs[0].Err == "" || rs[1].Err == "" {
		t.Fatalf("%+v %v", rs, err)
	}
	if now, _ := os.ReadFile(cbz); !bytes.Equal(now, orig) {
		t.Fatal("failed convert changed the original")
	}
	if ents, _ := os.ReadDir(filepath.Join(root, "Series")); len(ents) != 2 {
		t.Fatalf("left behind: %v", ents)
	}

	a, _ := newApp(t, "  []", encoder(halve)...)
	rs, err = a.Convert(ctx, io.Discard, []string{root}, ConvertOpts{})
	if err != nil || len(rs) != 2 || rs[0].Err != "" || rs[0].Size.Converted != 2 || rs[0].Size.Pages != 3 {
		t.Fatalf("%+v %v", rs, err)
	}
	if got := zipNames(t, cbz); !slices.Equal(got, []string{"01.jxl", "02.jxl", "03.jxl", "ComicInfo.xml"}) {
		t.Fatal(got)
	}
	if _, err := os.Stat(filepath.Join(chdir, "01.jxl")); err != nil {
		t.Fatal("dir chapter not converted:", err)
	}
	// Re-running finds nothing left to do.
	rs, _ = a.Convert(ctx, io.Discard, []string{root}, ConvertOpts{})
	if !rs[0].Skipped || !rs[1].Skipped {
		t.Fatalf("re-run should skip: %+v", rs)
	}
}

func TestConvertRename(t *testing.T) {
	ctx := context.Background()
	ls := func(dir string) []string {
		var names []string
		ents, _ := os.ReadDir(dir)
		for _, e := range ents {
			names = append(names, e.Name())
		}
		return names
	}
	run := func(a *App, root string) {
		t.Helper()
		rs, err := a.Convert(ctx, io.Discard, []string{root}, ConvertOpts{Rename: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rs {
			if r.Err != "" {
				t.Fatal(r.Path, r.Err)
			}
		}
	}

	// Without a {converted} block there's nothing to append.
	plain, _ := newApp(t, "  []", append(encoder(halve), "download.template={num}")...)
	if _, err := plain.Convert(ctx, io.Discard, []string{t.TempDir()}, ConvertOpts{Rename: true}); err == nil {
		t.Fatal("want error for a template without {converted}")
	}

	// Pages shrink: a v2 chapter (JPEG only) is converted and renamed, with its external metadata.
	root := t.TempDir()
	writeCBZ(t, filepath.Join(root, "001 - v2.cbz"), map[string]string{"01.jpg": "jpegjpeg"})
	os.WriteFile(filepath.Join(root, "001 - v2.ComicInfo.xml"), []byte("<ComicInfo/>"), 0o644)
	a, _ := newApp(t, "  []", encoder(halve)...)
	run(a, root)
	if got, want := ls(root), []string{"001 - v2 (jxl).ComicInfo.xml", "001 - v2 (jxl).cbz"}; !slices.Equal(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}

	// Pages grow (keep: smaller keeps every original): only chapters that already hold a .jxl page are tagged.
	root = t.TempDir()
	writeCBZ(t, filepath.Join(root, "001 - never shrinks.cbz"), map[string]string{"01.jpg": "jpegjpeg"})
	writeCBZ(t, filepath.Join(root, "002 - script (jxl).cbz"), map[string]string{"01.jxl": "x"})
	writeCBZ(t, filepath.Join(root, "003 - v3 full.cbz"), map[string]string{"01.jxl": "x"})
	writeCBZ(t, filepath.Join(root, "004 - v3 partial.cbz"), map[string]string{"01.jxl": "x", "02.jpg": "jpegjpeg"})
	grow, _ := newApp(t, "  []", append(encoder(`cat "$0" "$0" > "$1"`), "download.convert.keep=smaller")...)
	run(grow, root)
	want := []string{
		"001 - never shrinks.cbz",    // no JPEG XL page: untagged
		"002 - script (jxl).cbz",     // already tagged: not doubled
		"003 - v3 full (jxl).cbz",    // converted earlier, untagged: tagged now
		"004 - v3 partial (jxl).cbz", // some pages JPEG XL: tagged
	}
	if got := ls(root); !slices.Equal(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestFindChaptersSymlinks(t *testing.T) {
	base := t.TempDir()
	lib, other := filepath.Join(base, "lib"), filepath.Join(base, "other")
	writeCBZ(t, filepath.Join(lib, "Berserk", "001.cbz"), map[string]string{"01.jpg": "x"})
	writeCBZ(t, filepath.Join(other, "Dandadan", "001.cbz"), map[string]string{"01.jpg": "x"})
	os.MkdirAll(filepath.Join(other, "Loose"), 0o755) // a directory chapter
	os.WriteFile(filepath.Join(other, "Loose", "01.png"), []byte("x"), 0o644)
	os.Symlink(filepath.Join(other, "Dandadan"), filepath.Join(lib, "Dandadan"))                    // symlinked manga folder
	os.Symlink(filepath.Join(other, "Dandadan", "001.cbz"), filepath.Join(lib, "Berserk", "x.cbz")) // symlinked chapter: same file
	os.Symlink(lib, filepath.Join(lib, "Berserk", "loop"))                                          // cycle
	os.Symlink(filepath.Join(base, "gone"), filepath.Join(lib, "dangling"))
	os.Symlink(lib, filepath.Join(base, "link"))

	real := func(p string) string { r, _ := filepath.EvalSymlinks(p); return r }
	berserk, dandadan := real(filepath.Join(lib, "Berserk", "001.cbz")), real(filepath.Join(other, "Dandadan", "001.cbz"))
	for _, c := range []struct {
		name   string
		paths  []string
		follow bool
		want   []string
	}{
		{"links inside are skipped", []string{lib}, false, []string{berserk}},
		{"a linked path given is resolved", []string{filepath.Join(base, "link")}, false, []string{berserk}},
		{"-L follows, once each, through a cycle", []string{lib}, true, []string{berserk, dandadan}},
		{"a chapter directory given directly", []string{filepath.Join(other, "Loose")}, false, []string{real(filepath.Join(other, "Loose"))}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := findChapters(io.Discard, c.paths, c.follow, false)
			slices.Sort(got)
			slices.Sort(c.want)
			if err != nil || !slices.Equal(got, c.want) {
				t.Fatalf("got %q %v\nwant %q", got, err, c.want)
			}
		})
	}
}

// A series folder with a cover beside its chapters is searched, not converted
// as one chapter of images; "." works as a path.
func TestFindChaptersSeriesFolder(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	os.WriteFile(filepath.Join(dir, "cover.jpg"), []byte("x"), 0o644)
	writeCBZ(t, filepath.Join(dir, "001.cbz"), map[string]string{"01.jpg": "x"})
	os.MkdirAll(filepath.Join(dir, "Loose"), 0o755)
	os.WriteFile(filepath.Join(dir, "Loose", "01.png"), []byte("x"), 0o644)
	t.Chdir(dir)
	got, err := findChapters(io.Discard, []string{"."}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(dir, "001.cbz"), filepath.Join(dir, "Loose")}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("found %v, want %v", got, want)
	}
}

// A folder with images and a subfolder is searched, not rebuilt as one chapter
// (which would drop the subfolder).
func TestFindChaptersSkipsFolderWithSubfolders(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	os.WriteFile(filepath.Join(dir, "01.jpg"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(dir, "extras"), 0o755)
	os.WriteFile(filepath.Join(dir, "extras", "notes.txt"), []byte("x"), 0o644)
	got, err := findChapters(io.Discard, []string{dir}, false, false)
	if err != nil || len(got) != 0 {
		t.Fatalf("found %v %v, want nothing", got, err)
	}
}

// A run killed between swap's two renames leaves only 002.old and 002.part;
// the next run puts the original back and converts it.
func TestConvertRecoversInterruptedSwap(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	ch := filepath.Join(root, "002")
	os.MkdirAll(ch+".old", 0o755)
	os.WriteFile(filepath.Join(ch+".old", "01.png"), []byte("pngpngpng"), 0o644)
	os.MkdirAll(ch+".part", 0o755)
	a, _ := newApp(t, "  []", encoder(halve)...)
	rs, err := a.Convert(context.Background(), io.Discard, []string{root}, ConvertOpts{})
	if err != nil || len(rs) != 1 || rs[0].Path != ch || rs[0].Err != "" {
		t.Fatalf("%+v %v", rs, err)
	}
	if ents, _ := os.ReadDir(root); len(ents) != 1 || ents[0].Name() != "002" {
		t.Fatalf("left behind: %v", ents)
	}
	if _, err := os.Stat(filepath.Join(ch, "01.jxl")); err != nil {
		t.Fatal(err)
	}
}

// With keep: smaller and no page shrinking, the original isn't rewritten.
func TestConvertKeepsOriginalWhenNothingShrinks(t *testing.T) {
	cbz := filepath.Join(t.TempDir(), "001.cbz")
	writeCBZ(t, cbz, map[string]string{"01.jpg": "jpegjpeg"})
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	os.Chtimes(cbz, old, old)
	a, _ := newApp(t, "  []", append(encoder(`cat "$0" "$0" > "$1"`), "download.convert.keep=smaller")...)
	var out bytes.Buffer
	rs, err := a.Convert(context.Background(), &out, []string{cbz}, ConvertOpts{})
	if err != nil || len(rs) != 1 || rs[0].Err != "" || rs[0].Size.Kept != 1 || !strings.Contains(out.String(), "(kept original)") {
		t.Fatalf("%+v %v\n%s", rs, err, out.String())
	}
	if fi, _ := os.Stat(cbz); !fi.ModTime().Equal(old) {
		t.Fatal("original rewritten")
	}
	if _, err := os.Stat(cbz + ".part"); err == nil {
		t.Fatal(".part left behind")
	}
}

// Only a chapter folder stranded beside its .part is restored: not a lone
// backup, not the folder given, and not on dry run.
func TestConvertLeavesOtherOldFolders(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	lib := filepath.Join(root, "Library.old")            // the path given
	os.MkdirAll(filepath.Join(lib, "backup.old"), 0o755) // no .part beside it
	os.WriteFile(filepath.Join(lib, "backup.old", "01.png"), []byte("png"), 0o644)
	os.MkdirAll(filepath.Join(lib, "002.old"), 0o755) // a killed swap
	os.WriteFile(filepath.Join(lib, "002.old", "01.png"), []byte("png"), 0o644)
	os.MkdirAll(filepath.Join(lib, "002.part"), 0o755)
	writeCBZ(t, filepath.Join(lib, "001.cbz"), map[string]string{"01.jxl": "x"})
	a, _ := newApp(t, "  []", encoder(halve)...)
	var out bytes.Buffer
	if _, err := a.Convert(context.Background(), &out, []string{lib}, ConvertOpts{DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(lib, "002.old")); err != nil || !strings.Contains(out.String(), "would restore") {
		t.Fatalf("dry run restored: %v\n%s", err, out.String())
	}
	if _, err := a.Convert(context.Background(), io.Discard, []string{lib}, ConvertOpts{}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{lib, filepath.Join(lib, "backup.old"), filepath.Join(lib, "002")} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
	}
}

// NAS and OS cache folders don't stop a folder being a chapter; other dot
// folders do (they'd be lost on rebuild). Only a subfolder that isn't a chapter
// is reported: a cover beside chapter folders is normal.
func TestConvertSubfolders(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	page := func(dir string) {
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, "01.png"), []byte("pngpngpng"), 0o644)
	}
	series := filepath.Join(root, "Series")
	page(series)                       // cover beside chapter folders
	page(filepath.Join(series, "001")) // a chapter
	os.MkdirAll(filepath.Join(series, "001", "@eaDir"), 0o755)
	notes := filepath.Join(root, "Notes")
	page(notes)
	os.MkdirAll(filepath.Join(notes, ".notes"), 0o755) // the user's: keep the folder whole
	a, _ := newApp(t, "  []", encoder(halve)...)
	var out bytes.Buffer
	rs, err := a.Convert(context.Background(), &out, []string{root}, ConvertOpts{})
	if err != nil || len(rs) != 1 || rs[0].Path != filepath.Join(series, "001") || rs[0].Err != "" {
		t.Fatalf("%+v %v", rs, err)
	}
	if o := out.String(); strings.Contains(o, "in Series") || !strings.Contains(o, "Notes: has subfolder .notes") {
		t.Fatal(o)
	}
	if _, err := os.Stat(filepath.Join(notes, ".notes")); err != nil {
		t.Fatal(err)
	}
}
