package download

import (
	"archive/zip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/browningluke/mangathr/v3/internal/config"
	"github.com/browningluke/mangathr/v3/internal/convert"
	"github.com/browningluke/mangathr/v3/internal/source"
)

func TestName(t *testing.T) {
	c := source.Chapter{Num: "2.5", Title: "A/B?", Groups: []string{"G1", "G2"}}
	for tmpl, want := range map[string]string{
		config.DefaultTemplate:               "002.5 - Chapter 2.5 - AB [G1, G2]",
		"{num:3} - {source:<.>} - {manga}":   "002.5 - Mangadex - Series",
		"{source}{lang: (<.>)}{title::<.>:}": "MangadexAB", // empty lang dropped; ':' kept in affixes, then cleaned
		"{num} {unknown} {groups:[<.>]}":     "2.5 {unknown} [G1, G2]",
		"Ch {num:2}{title: - <.>}...":        "Ch 02.5 - AB",
	} {
		if got := Name(tmpl, "Mangadex", "Series", c, ""); got != want {
			t.Errorf("%q: got %q want %q", tmpl, got, want)
		}
	}
	if got := Name(config.DefaultTemplate, "Mangadex", "Series", c, "jxl"); got != "002.5 - Chapter 2.5 - AB [G1, G2] (jxl)" {
		t.Errorf("converted: %q", got)
	}
	for tmpl, want := range map[string]string{config.DefaultTemplate: " (jxl)", "{num}{converted:-<.>}": "-jxl", "{num}": ""} {
		if got := ConvertedBlock(tmpl, "jxl"); got != want {
			t.Errorf("ConvertedBlock(%q) = %q, want %q", tmpl, got, want)
		}
	}
	long := strings.Repeat("é", 150) // 300 bytes
	if got := Clean(long); len(got) > 200 || !utf8.ValidString(got) {
		t.Errorf("clean long: %d bytes", len(got))
	}
	if got := pad("12", 1); got != "12" {
		t.Error(got)
	}
}

var png = []byte("\x89PNG\r\n\x1a\n0000")

func setup(t *testing.T, mutate func(*config.Download)) (*Downloader, []source.Page, Job) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bad" {
			w.WriteHeader(404)
			return
		}
		w.Write(png)
	}))
	t.Cleanup(srv.Close)
	cfg := config.Default().Download
	cfg.PageDelay = 0
	if mutate != nil {
		mutate(&cfg)
	}
	d, err := New(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	var pages []source.Page
	for range 10 {
		pages = append(pages, source.Page{URL: srv.URL + "/p"})
	}
	return d, pages, Job{Dir: filepath.Join(t.TempDir(), "Series"), Template: "{num:3}", Source: "Mangadex",
		Series: "Series", Chapter: source.Chapter{Num: "1"}}
}

func TestCBZInternalMetadata(t *testing.T) {
	d, pages, j := setup(t, nil)
	n := 0
	path, _, err := d.Chapter(context.Background(), pages, j, func() { n++ })
	if err != nil || n != 10 || filepath.Base(path) != "001.cbz" {
		t.Fatalf("%s %v n=%d", path, err, n)
	}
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
	if len(names) != 11 || names[0] != "01.png" || names[10] != "ComicInfo.xml" {
		t.Fatalf("zip contents: %v", names)
	}
	if _, _, err := d.Chapter(context.Background(), pages, j, nil); !errors.Is(err, ErrExists) {
		t.Fatalf("second run: %v", err)
	}
}

func TestDirExternalMetadata(t *testing.T) {
	d, pages, j := setup(t, func(c *config.Download) {
		c.Format, c.Metadata.Agent, c.Metadata.Location = "dir", "json", "both"
	})
	path, _, err := d.Chapter(context.Background(), pages, j, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{filepath.Join(path, "metadata.json"), filepath.Join(path, "10.png"), path + ".json"} {
		if _, err := os.Stat(f); err != nil {
			t.Error(err)
		}
	}
}

func TestFailureCleansUp(t *testing.T) {
	d, pages, j := setup(t, func(c *config.Download) { c.Retries = 0 })
	pages[3].URL = pages[3].URL[:len(pages[3].URL)-2] + "/bad"
	if _, _, err := d.Chapter(context.Background(), pages, j, nil); err == nil {
		t.Fatal("want error")
	}
	entries, _ := os.ReadDir(j.Dir)
	if len(entries) != 0 {
		t.Fatalf("left behind: %v", entries)
	}
}

// fakeEncoder is a shell one-liner standing in for cjxl: script gets $0=in, $1=out.
func fakeEncoder(script string) *convert.Converter {
	cfg := config.Default().Download.Convert
	cfg.Command, cfg.Args = "sh", []string{"-c", script, "{in}", "{out}"}
	return convert.New(cfg)
}

func TestConvertPages(t *testing.T) {
	d, pages, j := setup(t, nil)
	d.conv = fakeEncoder(`head -c 6 "$0" > "$1"`) // 12-byte png → 6 bytes
	path, st, err := d.Chapter(context.Background(), pages, j, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st != (convert.Stats{Pages: 10, Converted: 10, Before: 120, After: 60}) {
		t.Fatalf("stats: %+v", st)
	}
	z, _ := zip.OpenReader(path)
	defer z.Close()
	// Pages are added as they finish, so look the first one up by name.
	i := slices.IndexFunc(z.File, func(f *zip.File) bool { return f.Name == "01.jxl" })
	if i < 0 || z.File[i].UncompressedSize64 != 6 {
		t.Fatalf("first page missing or wrong size: %d", i)
	}
}

// The {converted} block is filled only when at least one page ended up converted.
func TestConvertedName(t *testing.T) {
	for _, c := range []struct {
		name, script, keep, onError, want string
	}{
		{"converted", `head -c 6 "$0" > "$1"`, "always", "fail", "001 (jxl).cbz"},
		{"all larger, keep smaller", `cat "$0" "$0" > "$1"`, "smaller", "fail", "001.cbz"},
		{"all failed, keep original", `exit 3`, "always", "keep_original", "001.cbz"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, pages, j := setup(t, nil)
			j.Template = "{num:3}{converted: (<.>)}"
			cfg := config.Default().Download.Convert
			cfg.Command, cfg.Args, cfg.Keep, cfg.OnError = "sh", []string{"-c", c.script, "{in}", "{out}"}, c.keep, c.onError
			d.conv = convert.New(cfg)
			path, _, err := d.Chapter(context.Background(), pages, j, nil)
			if err != nil || filepath.Base(path) != c.want {
				t.Fatalf("got %q %v, want %q", filepath.Base(path), err, c.want)
			}
			// Found again under whichever name it got: no duplicate download.
			if again, _, err := d.Chapter(context.Background(), pages, j, nil); !errors.Is(err, ErrExists) || again != path {
				t.Fatalf("re-download: %q %v", again, err)
			}
		})
	}
}

func TestConvertFailureFailsChapter(t *testing.T) {
	d, pages, j := setup(t, nil)
	d.conv = fakeEncoder(`exit 3`)
	if _, st, err := d.Chapter(context.Background(), pages, j, nil); err == nil || st.Failed == 0 {
		t.Fatalf("want failure, got %v %+v", err, st)
	}
	if entries, _ := os.ReadDir(j.Dir); len(entries) != 0 {
		t.Fatalf("left behind: %v", entries)
	}
}

// A chapter renamed by convert --rename (block after the " [id]" suffix, long
// stems shortened) is found, and recognised as tagged.
func TestExistingRenamed(t *testing.T) {
	d, pages, j := setup(t, nil)
	d.conv = fakeEncoder(`exit 1`)
	j.Template = "{num:3}{title: - <.>}{converted: (<.>)}"
	j.Chapter.Title = strings.Repeat("x", 250)
	j.Suffix = " [abc]"
	stem := j.name("")
	renamed := Tagged(stem, " (jxl)")
	if !strings.HasSuffix(renamed, " (jxl)") || len(renamed) > maxName || !HasTag(renamed, " (jxl)") {
		t.Fatalf("Tagged = %q", renamed)
	}
	if !HasTag("001 (jxl) [abc]", " (jxl)") || HasTag(stem, " (jxl)") {
		t.Fatal("HasTag")
	}
	os.MkdirAll(j.Dir, 0o755)
	os.WriteFile(filepath.Join(j.Dir, renamed+".cbz"), nil, 0o644)
	if _, _, err := d.Chapter(context.Background(), pages, j, nil); !errors.Is(err, ErrExists) {
		t.Fatalf("renamed chapter not recognised: %v", err)
	}
}

// Two chapters whose names are cut at the cap (the second told apart by " [id]")
// keep distinct renamed names, so the second isn't taken for the first.
func TestTaggedKeepsSuffix(t *testing.T) {
	d, pages, a := setup(t, nil)
	d.conv = fakeEncoder(`exit 1`)
	a.Template = "{num:3}{title: - <.>}{converted: (<.>)}"
	a.Chapter.Title = strings.Repeat("x", 250)
	b := a
	b.Suffix = " [abc12345]"
	if got := Tagged(b.name(""), " (jxl)"); !strings.HasSuffix(got, " [abc12345] (jxl)") || len(got) > maxName {
		t.Fatalf("Tagged = %q", got)
	}
	os.MkdirAll(a.Dir, 0o755)
	os.WriteFile(filepath.Join(a.Dir, Tagged(a.name(""), " (jxl)")+".cbz"), nil, 0o644)
	if _, _, err := d.Chapter(context.Background(), pages, b, nil); errors.Is(err, ErrExists) {
		t.Fatal("a different chapter was taken as already downloaded")
	}
	Tagged("abc", " ("+strings.Repeat("y", 210)+")") // a block over the cap must not hang
}
