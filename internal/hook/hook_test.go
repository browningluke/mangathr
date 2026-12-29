package hook

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

type fakeSender struct {
	got  *[]any
	fail bool
}

func (f fakeSender) Send(_ context.Context, data any) error {
	*f.got = append(*f.got, data)
	if f.fail {
		return errors.New("boom")
	}
	return nil
}

func nodes(t *testing.T, s string) []yaml.Node {
	t.Helper()
	var n []yaml.Node
	if err := yaml.Unmarshal([]byte(s), &n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDispatcher(t *testing.T) {
	sent := map[string]*[]any{}
	Register("fake", func(n *yaml.Node) (Sender, error) {
		var c struct {
			Common `yaml:",inline"`
			Fail   bool `yaml:"fail"`
		}
		n.Decode(&c)
		sent[c.Name] = &[]any{}
		return fakeSender{sent[c.Name], c.Fail}, nil
	})
	d, err := New(nodes(t, `
- {type: fake, name: each, on: [download.chapter, update.success, update.error]}
- {type: fake, name: agg, on: [update.success, update.error], aggregate: true}
- {type: fake, name: aggEmpty, on: [update.success], aggregate: true, fireIfEmpty: true}
- {type: fake, name: abort, on: [update.error], abortOnError: true, fail: true}
- {type: fake, name: soft, on: [update.error], fail: true}
`))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	d.Fire(ctx, DownloadChapter, Context{Chapter: Chapter{Count: 1}})
	d.Fire(ctx, UpdateSuccess, Context{Manga: Manga{Title: "A"}}) // 0 chapters: gated for "each"
	d.Fire(ctx, UpdateSuccess, Context{Manga: Manga{Title: "B"}, Chapter: Chapter{Count: 2}})
	err = d.Fire(ctx, UpdateError, Context{Manga: Manga{Title: "A"}, Error: &Error{"x"}})
	if err == nil || !strings.Contains(err.Error(), `hook "abort"`) {
		t.Fatalf("abortOnError should propagate, soft should not: %v", err)
	}
	if len(*sent["each"]) != 3 { // chapter, B success, error (errors are never "empty")
		t.Errorf("each: %d", len(*sent["each"]))
	}
	if len(*sent["agg"]) != 0 {
		t.Error("aggregate sent early")
	}

	if err := d.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	a := (*sent["agg"])[0].(Aggregate) // A's "0 new" success is counted but not listed
	if len(a.Items) != 2 || a.ChapterCount != 2 || a.ErrorCount != 1 || a.MangaCount != 2 {
		t.Errorf("aggregate: %+v", a)
	}

	// A second, empty run: agg is gated, aggEmpty still fires.
	d.Flush(ctx)
	if len(*sent["agg"]) != 1 || len(*sent["aggEmpty"]) != 2 {
		t.Errorf("empty flush: agg=%d aggEmpty=%d", len(*sent["agg"]), len(*sent["aggEmpty"]))
	}
}

func TestValidation(t *testing.T) {
	_, err := New(nodes(t, `
- {type: nope, name: a, on: [update.success]}
- {type: exec, on: [], command: x}
- {type: exec, name: c, on: [bad.event], command: x}
- {type: webhook, name: d, on: [update.success]}
- {type: exec, name: e, on: [update.success], command: x, args: ["{{ .Broken "]}
- {type: discord, name: f, on: [update.success], webhookURL: x}
`))
	for _, want := range []string{"unknown type", "name is required", "at least one event", "bad.event", "url is required", "args[0]", "template.message is required"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
}

func TestHTTPTypes(t *testing.T) {
	var bodies, auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		auths = append(auths, r.Header.Get("Authorization"))
		w.WriteHeader(204)
	}))
	defer srv.Close()

	d, err := New(nodes(t, `
- type: discord
  name: dc
  on: [download.chapter]
  webhookURL: `+srv.URL+`
  embed: true
  template: {title: "{{ .Manga.Title }}", description: "ch {{ .Chapter.Num }}", color: 5}
- type: webhook
  name: wh
  on: [download.chapter]
  url: `+srv.URL+`
  successCode: 204
  body: '{"path": "{{ .Chapter.Path }}"}'
  headers: {Authorization: "Bearer {{ .Manga.Source }}"}
`))
	if err != nil {
		t.Fatal(err)
	}
	c := Context{Manga: Manga{Title: "T", Source: "Mangadex"}, Chapter: Chapter{Num: "3", Path: "/p", Count: 1}}
	if err := d.Fire(context.Background(), DownloadChapter, c); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 ||
		bodies[0] != `{"embeds":[{"color":5,"description":"ch 3","title":"T"}]}` ||
		bodies[1] != `{"path": "/p"}` || auths[1] != "Bearer Mangadex" {
		t.Errorf("bodies=%q auths=%q", bodies, auths)
	}
}

func TestFit(t *testing.T) {
	var b strings.Builder
	for range 200 {
		b.WriteString("• **Some Long Manga Title Ünïcode**: 0 new\n")
	}
	got := fit(b.String(), 4096)
	kept := strings.Count(got, "\n")
	if n := utf8.RuneCountInString(got); n > 4096 || n < 4000 || !strings.HasSuffix(got, fmt.Sprintf("\n…and %d more", 200-kept)) {
		t.Errorf("%d runes, %d lines kept, ends %q", n, kept, got[len(got)-30:])
	}
	if fit("short\n", 10) != "short\n" || fit(strings.Repeat("x", 20), 15) != "…and 1 more" {
		t.Error("fit edge cases")
	}
}

func TestExec(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	d, err := New(nodes(t, `
- type: exec
  name: x
  on: [download.chapter]
  abortOnError: true
  command: sh
  args: ["-c", 'printf "%s %s" "$1" "$NUM" > `+out+`', "_", "{{ .Chapter.Path }}"]
  env: {NUM: "{{ .Chapter.Num }}"}
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Fire(context.Background(), DownloadChapter, Context{Chapter: Chapter{Path: "/a b", Num: "7", Count: 1}}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); string(b) != "/a b 7" {
		t.Errorf("got %q", b)
	}
}

func TestBytesFunc(t *testing.T) {
	tm, err := Template("t", "{{ bytes .Chapter.SizeBefore }} → {{ bytes .Chapter.SizeAfter }}")
	if err != nil {
		t.Fatal(err)
	}
	got, err := Render(tm, Context{Chapter: Chapter{SizeBefore: 4_100_000, SizeAfter: 999}})
	if err != nil || got != "4.1 MB → 999 B" {
		t.Fatalf("%q %v", got, err)
	}
}
