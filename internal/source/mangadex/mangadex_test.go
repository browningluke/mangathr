package mangadex

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/browningluke/mangathr/v3/internal/httpx"
	"github.com/browningluke/mangathr/v3/internal/source"
)

const (
	mangaID   = "f9c33607-9180-4ba6-b85c-e4b5faee7192"
	chapterID = "a0b1c2d3-0000-4000-8000-000000000001"
)

func fake(t *testing.T, cfg string) *MangaDex {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/manga" && r.URL.Query().Get("title") == "test":
			fmt.Fprintf(w, `{"data":[{"id":%q,"attributes":{"title":{"ja":"テスト"},"altTitles":[{"en":"Official Test Manga"}]}}]}`, mangaID)
		case r.URL.Path == "/chapter/"+chapterID:
			fmt.Fprintf(w, `{"data":{"id":%q,"relationships":[{"id":"g","type":"scanlation_group"},{"id":%q,"type":"manga"}]}}`, chapterID, mangaID)
		case r.URL.Path == "/manga/"+mangaID:
			fmt.Fprintf(w, `{"data":{"id":%q,"attributes":{"title":{"en":"Official \"Test\" Manga"}}}}`, mangaID)
		case strings.HasSuffix(r.URL.Path, "/feed"):
			q := r.URL.Query()
			if got := q["translatedLanguage[]"]; strings.Join(got, ",") != "en,fr" {
				t.Errorf("languages not sent: %v", got)
			}
			// Configured ratings only filter search; a chosen or synced manga gets every chapter.
			if got := q["contentRating[]"]; !slices.Contains(got, "pornographic") {
				t.Errorf("feed filtered by rating: %v", got)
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
	// A chapter URL resolves to its manga.
	if res, err := m.Search(ctx, "https://mangadex.org/chapter/"+chapterID+"/1"); err != nil || len(res) != 1 || res[0].ID != mangaID {
		t.Fatalf("search by chapter url: %+v %v", res, err)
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

func TestListed(t *testing.T) {
	const pub, priv = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	var mangaCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authed := r.Header.Get("Authorization") == "Bearer tok"
		switch r.URL.Path {
		case "/token":
			fmt.Fprint(w, `{"access_token":"tok"}`)
		case "/list/" + pub:
			fmt.Fprint(w, `{"data":{"relationships":[{"id":"u","type":"user"},{"id":"a","type":"manga"},{"id":"b","type":"manga"}]}}`)
		case "/list/" + priv:
			if !authed { // MangaDex hides private lists
				w.WriteHeader(404)
				return
			}
			fmt.Fprint(w, `{"data":{"relationships":[{"id":"b","type":"manga"},{"id":"c","type":"manga"}]}}`)
		case "/manga":
			mangaCalls++
			q := r.URL.Query()
			if authed || !slices.Contains(q["contentRating[]"], "pornographic") {
				t.Errorf("/manga: authed=%v ratings=%v", authed, q["contentRating[]"])
			}
			var data []string
			for _, id := range q["ids[]"] {
				data = append(data, fmt.Sprintf(`{"id":%q,"attributes":{"title":{"en":%q}}}`, id, strings.ToUpper(id)))
			}
			fmt.Fprintf(w, `{"data":[%s]}`, strings.Join(data, ","))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	load := func(cfg string) *MangaDex {
		var n yaml.Node
		yaml.Unmarshal([]byte(cfg), &n)
		s, err := New(&n)
		if err != nil {
			t.Fatal(err)
		}
		m := s.(*MangaDex)
		m.api, m.auth = srv.URL, srv.URL+"/token"
		return m
	}

	// URLs are accepted; with an account, private lists resolve and duplicates collapse.
	m := load(`account: {clientId: c, lists: ["https://mangadex.org/list/` + pub + `/mangathr", ` + priv + `]}`)
	got, err := m.Followed(context.Background())
	var titles []string
	for _, g := range got {
		titles = append(titles, g.Title)
	}
	if err != nil || strings.Join(titles, ",") != "A,B,C" || mangaCalls != 1 {
		t.Fatalf("%v %v calls=%d", titles, err, mangaCalls)
	}

	// Without an account: public works, private gets a hint.
	if got, err := load(`account: {lists: [` + pub + `]}`).Followed(context.Background()); err != nil || len(got) != 2 {
		t.Fatalf("public: %v %v", got, err)
	}
	if _, err := load(`account: {lists: [` + priv + `]}`).Followed(context.Background()); err == nil || !strings.Contains(err.Error(), "private list") {
		t.Fatalf("private without account: %v", err)
	}

	var n yaml.Node
	yaml.Unmarshal([]byte(`account: {lists: [mangathr]}`), &n)
	if _, err := New(&n); err == nil {
		t.Fatal("non-UUID list accepted")
	}
}

func TestReport(t *testing.T) {
	reports := make(chan map[string]any, 8)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/at-home/server/c":
			fmt.Fprintf(w, `{"baseUrl":%q,"chapter":{"hash":"h","data":["1.png","2.png","slow.png"]}}`, srv.URL)
		case "/report":
			var rep map[string]any
			json.NewDecoder(r.Body).Decode(&rep)
			rep["ua"] = r.UserAgent()
			reports <- rep
		case "/data/h/1.png":
			w.Header().Set("X-Cache", "HIT from cache")
			w.Write([]byte("image"))
		case "/data/h/2.png":
			w.WriteHeader(http.StatusBadGateway)
		case "/data/h/slow.png":
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	s, _ := New(nil)
	m := s.(*MangaDex)
	m.api = srv.URL
	m.images.HTTP.Transport = reporter{next: http.DefaultTransport, url: srv.URL + "/report"}
	next := func() map[string]any {
		t.Helper()
		select {
		case rep := <-reports:
			return rep
		case <-time.After(5 * time.Second):
			t.Fatal("no report")
			return nil
		}
	}

	ctx := context.Background()
	pages, err := m.Pages(ctx, source.Chapter{ID: "c"})
	if err != nil || len(pages) != 3 {
		t.Fatalf("pages: %+v %v", pages, err)
	}
	if _, err := pages[0].Fetch(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if rep := next(); rep["success"] != true || rep["cached"] != true || rep["bytes"] != 5.0 ||
		rep["url"] != pages[0].URL || rep["ua"] != httpx.UserAgent {
		t.Errorf("success report: %v", rep)
	}
	// Every attempt is reported, and the downloader's retry count is used.
	if _, err := pages[1].Fetch(ctx, 1); err == nil {
		t.Fatal("want 502")
	}
	for range 2 {
		if rep := next(); rep["success"] != false || rep["cached"] != false {
			t.Errorf("failure report: %v", rep)
		}
	}
	// A timeout is the server's failure; a cancellation (a sibling page failed) is ours.
	tctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if _, err := pages[2].Fetch(tctx, 0); err == nil {
		t.Fatal("want timeout")
	}
	if rep := next(); rep["success"] != false {
		t.Errorf("timeout report: %v", rep)
	}
	cctx, cancel := context.WithCancel(ctx)
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := pages[2].Fetch(cctx, 0); err == nil {
		t.Fatal("want cancel")
	}
	select {
	case rep := <-reports:
		t.Errorf("cancelled fetch reported: %v", rep)
	case <-time.After(300 * time.Millisecond):
	}
}
