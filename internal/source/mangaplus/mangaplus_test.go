package mangaplus

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	pb "github.com/browningluke/mangathr/v3/internal/source/mangaplus/proto"
)

func ch(id uint32, name, sub string) *pb.Chapter {
	return &pb.Chapter{ChapterId: id, Name: name, SubTitle: sub}
}

func fake(t *testing.T) *MangaPlus {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Session-Token") == "" {
			t.Error("missing session token")
		}
		var res *pb.SuccessResult
		switch r.URL.Path {
		case "/title_list/allV2":
			res = &pb.SuccessResult{AllTitlesViewV2: &pb.AllTitlesViewV2{AllTitlesGroup: []*pb.AllTitlesGroup{
				{TheTitle: "One Piece", Titles: []*pb.Title{
					{TitleId: 2, Name: "ONE PIECE (es)", Language: pb.Language_SPANISH},
					{TitleId: 1, Name: "One Piece", Language: pb.Language_ENGLISH},
				}},
				{TheTitle: "Other", Titles: []*pb.Title{{TitleId: 3, Name: "Other"}}},
			}}}
		case "/title_detailV3":
			res = &pb.SuccessResult{TitleDetailView: &pb.TitleDetailView{
				Title: &pb.Title{TitleId: 100200, Name: "Polar Opposites", Language: pb.Language_SPANISH},
				Chapters: []*pb.ChapterBlock{{
					FirstChapterList: []*pb.Chapter{ch(1000, "#001", "Chapter 1: Hello There")},
					LastChapterList:  []*pb.Chapter{ch(1001, "#002", "Chapter 2: Bye"), ch(1002, "ex", "Extra")},
				}},
			}}
		case "/manga_viewer":
			if r.URL.Query().Get("split") != "no" || r.URL.Query().Get("img_quality") != "super_high" {
				t.Errorf("viewer query: %v", r.URL.Query())
			}
			res = &pb.SuccessResult{MangaViewer: &pb.MangaViewer{Pages: []*pb.Page{
				{Page: &pb.MangaPage{ImageUrl: "https://img/1"}},
				{}, // banner
				{Page: &pb.MangaPage{ImageUrl: "https://img/2", EncryptionKey: "0f"}},
			}}}
		}
		b, _ := proto.Marshal(&pb.Response{Success: res})
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	s, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	m := s.(*MangaPlus)
	m.api = srv.URL
	return m
}

func TestMangaPlus(t *testing.T) {
	ctx := context.Background()
	m := fake(t)

	res, err := m.Search(ctx, "one")
	if err != nil || len(res) != 1 || res[0].ID != "1" || res[0].Title != "One Piece" {
		t.Fatalf("search: %+v %v", res, err)
	}
	res, err = m.Search(ctx, "https://mangaplus.shueisha.co.jp/titles/100200")
	if err != nil || res[0].ID != "100200" || res[0].Title != "Polar Opposites" {
		t.Fatalf("search by url: %+v %v", res, err)
	}

	chs, err := m.Chapters(ctx, res[0])
	if err != nil || len(chs) != 3 {
		t.Fatalf("chapters: %+v %v", chs, err)
	}
	var got []string
	for _, c := range chs {
		got = append(got, c.ID+"="+c.Num+":"+c.Title+":"+c.Lang)
	}
	// Newest first; IDs are decimal chapter_id (DB compatibility); extras get neighbour+0.5.
	// Lang is the title's language, not the configured one.
	if strings.Join(got, " | ") != "1002=2.5:Extra:es | 1001=2:Bye:es | 1000=1:Hello There:es" {
		t.Fatalf("got %v", got)
	}

	pages, err := m.Pages(ctx, chs[0])
	if err != nil || len(pages) != 2 || pages[0].Decode != nil || pages[1].Decode == nil {
		t.Fatalf("pages: %+v %v", pages, err)
	}
	if b, _ := pages[1].Decode([]byte{0x0f, 0xf0}); b[0] != 0 || b[1] != 0xff {
		t.Errorf("xor: %x", b)
	}
}
