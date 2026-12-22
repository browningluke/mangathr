package metadata

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/browningluke/mangathr/v3/internal/source"
)

var info = Info{Series: "S", Source: "Mangadex", Pages: 12, Chapter: source.Chapter{
	ID: "x", Num: "3", Title: "Hi", Lang: "en", Date: "2022-07-22", URL: "https://u", Groups: []string{"G1", "G2"},
}}

func TestComicInfo(t *testing.T) {
	a, _ := Get("comicinfo")
	b, err := a.Render(info)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<Title>Chapter 3 - Hi</Title>", "<Series>S</Series>", "<Number>3</Number>",
		"<Year>2022</Year>", "<Month>07</Month>", "<Day>22</Day>", "<Editor>G1, G2</Editor>",
		"<PageCount>12</PageCount>", "<LanguageISO>en</LanguageISO>", "<Web>https://u</Web>",
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("missing %s in\n%s", want, b)
		}
	}
}

func TestJSON(t *testing.T) {
	a, _ := Get("json")
	b, err := a.Render(info)
	var got struct {
		Title   string
		Pages   int
		Chapter struct{ Num string }
	}
	if err != nil || json.Unmarshal(b, &got) != nil || got.Title != "Chapter 3 - Hi" || got.Pages != 12 || got.Chapter.Num != "3" {
		t.Fatalf("%s %v", b, err)
	}
}

func TestGet(t *testing.T) {
	if a, err := Get("none"); a != nil || err != nil {
		t.Error("none")
	}
	if _, err := Get("nope"); err == nil {
		t.Error("unknown agent should fail")
	}
}
