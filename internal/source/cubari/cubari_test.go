package cubari

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/browningluke/mangathr/v3/internal/source"
)

func fake(t *testing.T) *Cubari {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/read/api/gist/series/abc/":
			fmt.Fprint(w, `{"title":"Gist Series","groups":{"1":"A/B","2":"C"},
			  "chapters":{
			    "1":{"volume":"1","title":"Start","groups":{"1":["https://i/1.png","https://i/2.png"]},"release_date":{"1":1672531200}},
			    "1.5":{"volume":"1","title":"","groups":{"1":"/proxy/x","2":[{"src":"https://i/3.png"}]},"release_date":{"2":"1672617600"}}}}`)
		case "/read/api/imgchest/series/xyz/":
			fmt.Fprint(w, `{"title":null,"groups":{"1":"imgchest"},"chapters":{"1":{"groups":{"1":["https://i/1.png"]}}}}`)
		case "/proxy/x":
			fmt.Fprint(w, `[{"description":"","src":"https://i/p.png"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	s, _ := New(nil)
	c := s.(*Cubari)
	c.site = srv.URL
	return c
}

func TestCubari(t *testing.T) {
	ctx := context.Background()
	c := fake(t)

	res, err := c.Search(ctx, "https://cubari.moe/read/gist/abc/")
	if err != nil || len(res) != 1 || res[0].ID != "gist~abc" || res[0].Title != "Gist Series" {
		t.Fatalf("search: %+v %v", res, err)
	}
	if !c.CanTrack(res[0]) || c.CanTrack(source.Manga{ID: "imgur~x"}) {
		t.Error("CanTrack")
	}

	chs, err := c.Chapters(ctx, res[0])
	if err != nil || len(chs) != 3 {
		t.Fatalf("chapters: %+v %v", chs, err)
	}
	// Newest first; IDs are provider~slug~num~group (DB compatibility).
	var got []string
	for _, ch := range chs {
		got = append(got, ch.ID)
	}
	if strings.Join(got, " ") != "gist~abc~1.5~1 gist~abc~1.5~2 gist~abc~1~1" {
		t.Fatalf("ids: %v", got)
	}
	last := chs[2]
	if last.Title != "Start" || last.Date != "2023-01-01" || last.Groups[0] != "A, B" ||
		last.URL != "https://cubari.moe/read/gist/abc/1/1/" {
		t.Errorf("chapter: %+v", last)
	}
	if chs[1].Date != "2023-01-02" || chs[1].URL != "https://cubari.moe/read/gist/abc/1-5/1/" {
		t.Errorf("string release date: %+v", chs[1])
	}

	for id, want := range map[string]string{
		"gist~abc~1~1":   "https://i/2.png",
		"gist~abc~1.5~1": "https://i/p.png", // via proxy
		"gist~abc~1.5~2": "https://i/3.png", // imgur style
	} {
		pages, err := c.Pages(ctx, source.Chapter{ID: id})
		if err != nil || pages[len(pages)-1].URL != want {
			t.Errorf("%s: %+v %v", id, pages, err)
		}
	}
}

// Untitled albums need distinct names, or they'd share a directory and be skipped as already downloaded.
func TestUntitled(t *testing.T) {
	c := fake(t)
	m, err := c.Lookup(context.Background(), "imgchest~xyz")
	if err != nil || m.Title != "imgchest xyz" {
		t.Errorf("%+v %v", m, err)
	}
	chs, err := c.Chapters(context.Background(), m)
	if err != nil || len(chs) != 1 || chs[0].URL != "https://imgchest.com/p/xyz" {
		t.Errorf("%+v %v", chs, err)
	}
}

func TestParse(t *testing.T) {
	for q, want := range map[string]string{
		"https://imgur.com/a/AbCd12":            "imgur abcd12",
		"nhentai.net/g/123456/":                 "nhentai 123456",
		"123456":                                "nhentai 123456",
		"https://cubari.moe/read/imgchest/xyz/": "imgchest xyz",
		"gist~slug":                             "gist slug",
	} {
		p, s, err := parse(q)
		if err != nil || strings.ToLower(p+" "+s) != want {
			t.Errorf("%q: %s %s %v", q, p, s, err)
		}
	}
	for _, q := range []string{"mangasee~x", "https://cubari.moe/read/mangadex/x/", "hello"} {
		if _, _, err := parse(q); err == nil {
			t.Errorf("%q should fail", q)
		}
	}
}
