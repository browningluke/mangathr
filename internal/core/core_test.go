package core

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/browningluke/mangathr/v3/internal/config"
	"github.com/browningluke/mangathr/v3/internal/source"
	"github.com/browningluke/mangathr/v3/internal/store"
)

// fakeSource serves a mutable chapter list; pages come from an httptest server.
type fakeSource struct {
	mu    sync.Mutex
	chs   []source.Chapter
	pages string
}

var fake = &fakeSource{}

func init() {
	source.Register(source.Info{Name: "fake", Display: "Fake", New: func(*yaml.Node) (source.Source, error) { return fake, nil }})
}

func (f *fakeSource) Search(_ context.Context, q string) ([]source.Manga, error) {
	return []source.Manga{{ID: "m1", Title: "Fake: Series"}}, nil
}
func (f *fakeSource) Lookup(_ context.Context, id string) (source.Manga, error) {
	return source.Manga{ID: id, Title: "Fake: Series"}, nil
}
func (f *fakeSource) Chapters(context.Context, source.Manga) ([]source.Chapter, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]source.Chapter(nil), f.chs...), nil
}
func (f *fakeSource) Pages(context.Context, source.Chapter) ([]source.Page, error) {
	return []source.Page{{URL: f.pages}, {URL: f.pages}}, nil
}
func (f *fakeSource) Settings() source.Common { return source.Common{} }
func (f *fakeSource) Prune() bool             { return false }
func (f *fakeSource) Followed(context.Context) ([]source.Manga, error) {
	return []source.Manga{{ID: "m1", Title: "One"}, {ID: "m2", Title: "Two"}}, nil
}

func ch(n string, sort float64, group string) source.Chapter {
	return source.Chapter{ID: "c" + n, Num: n, Sort: sort, Groups: []string{group}}
}

func newApp(t *testing.T, hooks string, sets ...string) (*App, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("\x89PNG\r\n\x1a\n")) }))
	t.Cleanup(srv.Close)
	fake.pages = srv.URL

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config")
	os.WriteFile(cfgPath, []byte("hooks:\n"+hooks), 0o600)
	cfg, err := config.Load(cfgPath, append([]string{
		"database.sqlite.path=" + filepath.Join(dir, "db.sqlite"),
		"download.path=" + filepath.Join(dir, "dl"),
		"download.pageDelay=0s",
	}, sets...), nil)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(cfg, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a, dir
}

func TestTrackUpdateFlow(t *testing.T) {
	ctx := context.Background()
	log := filepath.Join(t.TempDir(), "hook.log")
	a, dir := newApp(t, `
  - type: exec
    name: log
    on: [download.chapter, update.success]
    command: sh
    args: ["-c", 'echo "$0" >> `+log+`', "{{ .Event }} {{ .Chapter.Count }} {{ .Chapter.Path }}"]
`)
	s, err := a.Source("FAKE")
	if err != nil {
		t.Fatal(err)
	}
	fake.chs = []source.Chapter{ch("3", 3, "A"), ch("2", 2, "B"), ch("1", 1, "A")}

	from := 2.0
	m, err := a.Track(ctx, s, source.Manga{ID: "m1", Title: "Fake: Series"}, TrackOpts{From: &from, Exclude: []string{"B"}})
	if err != nil {
		t.Fatal(err)
	}
	if m.Mapping != "Fake Series" {
		t.Errorf("mapping: %q", m.Mapping)
	}
	if _, err := a.Track(ctx, s, source.Manga{ID: "m1"}, TrackOpts{}); err == nil {
		t.Fatal("double track should fail")
	}

	// A new chapter appears. Update: ch1 was seen at track time, ch2 is excluded (group B), ch3 & ch4 download.
	fake.chs = append([]source.Chapter{ch("4", 4, "A")}, fake.chs...)
	ms, _ := a.Tracked(ctx, "fake", []string{"series"})
	if len(ms) != 1 {
		t.Fatalf("tracked: %v", ms)
	}

	reports := a.Update(ctx, ms, 1, true) // dry run changes nothing
	if reports[0].New != 2 || reports[0].Failed() {
		t.Fatalf("dry run: %+v", reports[0])
	}

	reports = a.Update(ctx, ms, 2, false)
	r := reports[0]
	if r.New != 2 || r.Failed() || len(r.Results) != 2 || r.Results[0].Chapter.Num != "3" {
		t.Fatalf("update: %+v", r)
	}
	for _, f := range []string{"003 - Chapter 3 [A].cbz", "004 - Chapter 4 [A].cbz"} {
		if _, err := os.Stat(filepath.Join(dir, "dl", "Fake Series", f)); err != nil {
			t.Error(err)
		}
	}

	ms, _ = a.Tracked(ctx, "", nil)
	if r := a.Update(ctx, ms, 1, false)[0]; r.New != 0 || r.Failed() {
		t.Fatalf("second update should find nothing: %+v", r)
	}

	b, _ := os.ReadFile(log)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	// 2 chapters + one update.success; the empty second update is gated (fireIfEmpty: false).
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "download.chapter 1 ") || lines[2] != "update.success 2" {
		t.Errorf("hook log:\n%s", b)
	}

	if err := a.Untrack(ctx, ms); err != nil {
		t.Fatal(err)
	}
	if ms, _ := a.Tracked(ctx, "", nil); len(ms) != 0 {
		t.Error("untrack")
	}
}

func TestUpdateReportsMissingSource(t *testing.T) {
	ctx := context.Background()
	a, _ := newApp(t, "  []")
	db, _ := a.DB(ctx)
	if _, err := db.Track(ctx, *storeManga("gone"), nil); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	a.Out = &out
	ms, _ := a.Tracked(ctx, "", nil)
	if r := a.Update(ctx, ms, 1, false)[0]; !r.Failed() || !strings.Contains(out.String(), "unknown source") {
		t.Fatalf("%+v %s", r, out.String())
	}
}

func storeManga(src string) *store.Manga {
	return &store.Manga{MangaID: "x", Source: src, Title: "Orphan", Mapping: "Orphan"}
}

// An unseen chapter whose filename is already taken (by a different chapter
// downloaded earlier) must be downloaded under a suffixed name, not skipped.
func TestUpdateNameTakenByOtherChapter(t *testing.T) {
	ctx := context.Background()
	a, dir := newApp(t, "  []")
	s, _ := a.Source("fake")
	fake.chs = []source.Chapter{ch("1", 1, "A")}
	if _, err := a.Track(ctx, s, source.Manga{ID: "m1", Title: "Fake: Series"}, TrackOpts{}); err != nil {
		t.Fatal(err)
	}
	// A re-upload: new ID, identical number/title/group, so an identical filename.
	fake.chs = []source.Chapter{{ID: "c1-reupload", Num: "1", Sort: 1, Groups: []string{"A"}}, ch("1", 1, "A")}
	taken := filepath.Join(dir, "dl", "Fake Series", "001 - Chapter 1 [A].cbz")
	os.MkdirAll(filepath.Dir(taken), 0o755)
	os.WriteFile(taken, []byte("old chapter"), 0o644)

	ms, _ := a.Tracked(ctx, "", nil)
	r := a.Update(ctx, ms, 1, false)[0]
	if r.New != 1 || r.Failed() || r.Results[0].Skipped || filepath.Base(r.Results[0].Path) != "001 - Chapter 1 [A] [c1].cbz" {
		t.Fatalf("%+v", r)
	}
}

func TestSync(t *testing.T) {
	ctx := context.Background()
	a, _ := newApp(t, "  []")
	s, _ := a.Source("fake")
	fake.chs = []source.Chapter{ch("1", 1, "A")}
	for _, id := range []string{"m1", "gone"} {
		if _, err := a.Track(ctx, s, source.Manga{ID: id, Title: id}, TrackOpts{}); err != nil {
			t.Fatal(err)
		}
	}

	r, err := a.Sync(ctx, io.Discard, s, true, true) // dry run
	if err != nil || len(r.Tracked) != 1 || r.Tracked[0] != "Two" || len(r.Untracked) != 1 {
		t.Fatalf("dry: %+v %v", r, err)
	}
	if ms, _ := a.Tracked(ctx, "", nil); len(ms) != 2 {
		t.Fatal("dry run changed the db")
	}

	if _, err := a.Sync(ctx, io.Discard, s, true, false); err != nil {
		t.Fatal(err)
	}
	ms, _ := a.Tracked(ctx, "", nil)
	var ids []string
	for _, m := range ms {
		ids = append(ids, m.MangaID+":"+strconv.Itoa(len(m.Edges.Chapters)))
	}
	slices.Sort(ids)
	if strings.Join(ids, " ") != "m1:1 m2:1" { // m2 tracked from now on (ch1 seen), "gone" pruned
		t.Fatalf("after sync: %v", ids)
	}
}
