package core

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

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
	if names := zipNames(t, filepath.Join(dir, "dl", "Conv", "001 - Chapter 1 [A].cbz")); !slices.Contains(names, "1.jxl") {
		t.Fatalf("pages not converted: %v", names)
	}
}

func writeCBZ(t *testing.T, path string, files map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, n := range []string{"ComicInfo.xml", "01.jpg", "02.jpg", "03.jxl"} {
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
	rs, err := bad.Convert(ctx, io.Discard, []string{root}, false)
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
	rs, err = a.Convert(ctx, io.Discard, []string{root}, false)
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
	rs, _ = a.Convert(ctx, io.Discard, []string{root}, false)
	if !rs[0].Skipped || !rs[1].Skipped {
		t.Fatalf("re-run should skip: %+v", rs)
	}
}
