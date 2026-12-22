package mangadex

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/browningluke/mangathr/v3/internal/source"
)

const mangaID = "f9c33607-9180-4ba6-b85c-e4b5faee7192"

func fake(t *testing.T, cfg string) *MangaDex {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/manga" && r.URL.Query().Get("title") == "test":
			fmt.Fprintf(w, `{"data":[{"id":%q,"attributes":{"title":{"ja":"テスト"},"altTitles":[{"en":"Official Test Manga"}]}}]}`, mangaID)
		case r.URL.Path == "/manga/"+mangaID:
			fmt.Fprintf(w, `{"data":{"id":%q,"attributes":{"title":{"en":"Official \"Test\" Manga"}}}}`, mangaID)
		case strings.HasSuffix(r.URL.Path, "/feed"):
			q := r.URL.Query()
			if got := q["translatedLanguage[]"]; strings.Join(got, ",") != "en,fr" {
				t.Errorf("languages not sent: %v", got)
			}
			if q.Get("includeFuturePublishAt") != "0" || q.Get("includeEmptyPages") != "0" || q.Get("includeExternalUrl") != "0" {
				t.Errorf("undownloadable chapters not excluded: %v", q)
			}
			// two pages of feed: total 501 with limit 500
			if r.URL.Query().Get("offset") == "0" {
				fmt.Fprint(w, `{"total":501,"data":[
				  {"id":"c0","attributes":{"chapter":"9","pages":0}},
				  {"id":"c2","attributes":{"chapter":"2.5","pages":3,"title":"Two","translatedLanguage":"en","createdAt":"2023-01-02T00:00:00+00:00"},
				   "relationships":[{"type":"scanlation_group","attributes":{"name":"G1"}},{"type":"user","attributes":{}}]}]}`)
			} else {
				fmt.Fprint(w, `{"total":501,"data":[{"id":"c1","attributes":{"chapter":"","pages":1,"translatedLanguage":"fr"}}]}`)
			}
		case strings.HasPrefix(r.URL.Path, "/at-home/server/"):
			fmt.Fprint(w, `{"baseUrl":"https://cdn","chapter":{"hash":"h","data":["1.png","2.png"],"dataSaver":["1.jpg"]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	var n yaml.Node
	if err := yaml.Unmarshal([]byte(cfg), &n); err != nil {
		t.Fatal(err)
	}
	s, err := New(&n)
	if err != nil {
		t.Fatal(err)
	}
	m := s.(*MangaDex)
	m.api = srv.URL
	return m
}

func TestSearchLookupChaptersPages(t *testing.T) {
	ctx := context.Background()
	m := fake(t, "languages: [en, fr]\n")

	res, err := m.Search(ctx, "test")
	if err != nil || len(res) != 1 || res[0].Title != "Official Test Manga" || res[0].ID != mangaID {
		t.Fatalf("search: %+v %v", res, err)
	}
	// URL queries resolve to a lookup by ID.
	res, err = m.Search(ctx, "https://mangadex.org/title/"+mangaID+"/official-test-manga")
	if err != nil || len(res) != 1 || res[0].Title != `Official "Test" Manga` {
		t.Fatalf("search by url: %+v %v", res, err)
	}

	chs, err := m.Chapters(ctx, res[0])
	if err != nil || len(chs) != 2 {
		t.Fatalf("chapters: %+v %v", chs, err)
	}
	// IDs are the raw MangaDex chapter UUIDs (DB compatibility).
	c := chs[0]
	if c.ID != "c2" || c.Num != "2.5" || c.Sort != 2.5 || c.Date != "2023-01-02" ||
		strings.Join(c.Groups, ",") != "G1" || c.URL != "https://mangadex.org/chapter/c2" {
		t.Errorf("chapter: %+v", c)
	}
	if chs[1].Num != "0" || chs[1].Lang != "fr" {
		t.Errorf("oneshot: %+v", chs[1])
	}

	pages, err := m.Pages(ctx, c)
	if err != nil || len(pages) != 2 || pages[1].URL != "https://cdn/data/h/2.png" {
		t.Fatalf("pages: %+v %v", pages, err)
	}
	m.cfg.DataSaver = true
	if pages, _ = m.Pages(ctx, c); len(pages) != 1 || pages[0].URL != "https://cdn/data-saver/h/1.jpg" {
		t.Fatalf("data saver: %+v", pages)
	}
}

func TestConfigValidation(t *testing.T) {
	var n yaml.Node
	yaml.Unmarshal([]byte("ratings: [nope]"), &n)
	if _, err := New(&n); err == nil {
		t.Error("bad rating should fail")
	}
	yaml.Unmarshal([]byte("template: x\ngroups: {exclude: [A]}"), &n)
	s, err := New(&n)
	if err != nil || s.Settings().Template != "x" || s.Settings().Groups.Exclude[0] != "A" {
		t.Errorf("common settings: %+v %v", s, err)
	}
}

func TestFollowed(t *testing.T) {
	logins := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			r.ParseForm()
			if r.Form.Get("grant_type") != "password" || r.Form.Get("client_secret") != "s" || r.Form.Get("password") != "p" {
				w.WriteHeader(401)
				return
			}
			logins++
			fmt.Fprint(w, `{"access_token":"tok","refresh_token":"r"}`) // documented shape: no expires_in
		case "/user/follows/manga":
			if r.Header.Get("Authorization") != "Bearer tok" {
				w.WriteHeader(401)
				return
			}
			if r.URL.Query().Get("offset") == "0" {
				fmt.Fprint(w, `{"total":101,"data":[{"id":"a","attributes":{"title":{"en":"A"}}}]}`)
			} else {
				fmt.Fprint(w, `{"total":101,"data":[{"id":"b","attributes":{"title":{"en":"B"}}}]}`)
			}
		}
	}))
	defer srv.Close()

	var n yaml.Node
	yaml.Unmarshal([]byte("account: {clientId: c, clientSecret: s, username: u, password: p, prune: true}"), &n)
	s, _ := New(&n)
	m := s.(*MangaDex)
	m.api, m.auth = srv.URL, srv.URL+"/token"

	for range 2 {
		got, err := m.Followed(context.Background())
		if err != nil || len(got) != 2 || got[1].ID != "b" {
			t.Fatalf("%+v %v", got, err)
		}
	}
	if logins != 1 || !m.Prune() {
		t.Errorf("token not cached (logins=%d) or prune not read", logins)
	}

	s, _ = New(nil)
	if _, err := s.(*MangaDex).Followed(context.Background()); err != source.ErrNoAccount {
		t.Errorf("unconfigured: %v", err)
	}
}

func TestOffsetCap(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		fmt.Fprint(w, `{"total":10001,"data":[]}`)
	}))
	defer srv.Close()
	s, _ := New(nil)
	m := s.(*MangaDex)
	m.api = srv.URL
	if _, err := m.Chapters(context.Background(), source.Manga{ID: "x"}); err == nil || !strings.Contains(err.Error(), "10000-item limit") || hits != 1 {
		t.Fatalf("want a safe error after one request: %v (hits=%d)", err, hits)
	}
}
