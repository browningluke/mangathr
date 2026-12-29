package kmanga

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
)

func fake(t *testing.T) *KManga {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Get("X-Kmanga-Hash")) != 128 {
			t.Errorf("%s: missing hash", r.URL.Path)
		}
		var res any
		switch r.URL.Path {
		case "/search/title":
			res = map[string]any{"title_list": []map[string]any{{"title_id": 7, "title_name": "Seven"}}}
		case "/web/title/detail":
			if r.URL.Query().Get("title_id") == "404" { // unknown IDs are a 500
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			res = map[string]any{"web_title": map[string]any{"title_name": "Seven", "episode_id_list": []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}}}
		case "/episode/list":
			if r.Method != http.MethodPost || r.PostFormValue("episode_id_list") != "1,2,3,4,5,6,7,8,9,10" {
				t.Errorf("episode/list: %s %v", r.Method, r.PostForm)
			}
			paid := "x"
			res = map[string]any{"episode_list": []map[string]any{ // out of order on purpose
				{"episode_id": 2, "title_id": 7, "index": 2, "episode_name": "Notice", "start_time": "2024-01-02 10:00:00"},
				{"episode_id": 1, "title_id": 7, "index": 1, "episode_name": "Chapter 1: Start"},
				{"episode_id": 3, "title_id": 7, "index": 3, "episode_name": "Chapter 2(1)"},
				{"episode_id": 4, "title_id": 7, "index": 4, "episode_name": "Chapter 2(2)", "point": 50, "badge": 1, "rental_finish_time": &paid},
				{"episode_id": 5, "title_id": 7, "index": 5, "episode_name": "Epilogue(1)"},
				{"episode_id": 6, "title_id": 7, "index": 6, "episode_name": "Epilogue(2)"},
				{"episode_id": 7, "title_id": 7, "index": 7, "episode_name": "#08 Hash"},
				{"episode_id": 8, "title_id": 7, "index": 8, "episode_name": "CHAPTER 9 DEATH GAME (PART 2)"},
				{"episode_id": 9, "title_id": 7, "index": 9, "episode_name": "Chapter 10 Part 1 X"},
				{"episode_id": 10, "title_id": 7, "index": 10, "episode_name": "Chapter 11", "point": 50, "badge": 1},
			}}
		}
		json.NewEncoder(w).Encode(res)
	}))
	t.Cleanup(srv.Close)
	s, _ := New(nil)
	k := s.(*KManga)
	k.api = srv.URL
	return k
}

func TestChapters(t *testing.T) {
	k := fake(t)
	ms, err := k.Search(context.Background(), "sev")
	if err != nil || len(ms) != 1 || ms[0].ID != "7" {
		t.Fatalf("search: %v %v", ms, err)
	}
	if ms, err = k.Search(context.Background(), "404"); err != nil || len(ms) != 1 || ms[0].ID != "7" {
		t.Fatalf("unknown ID should fall back to keyword search: %v %v", ms, err)
	}
	if ms, err = k.Search(context.Background(), "https://kmanga.kodansha.com/title/7?utm=x"); err != nil || ms[0].Title != "Seven" {
		t.Fatalf("url search: %v %v", ms, err)
	}
	cs, err := k.Chapters(context.Background(), ms[0])
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cs {
		got = append(got, c.Num+"|"+c.Title+"|"+c.Date)
	}
	want := []string{ // 11 is locked
		"10.1|X|", "9.2|DEATH GAME (PART 2)|", "8|Hash|", "2.7|Epilogue(2)|", "2.7|Epilogue(1)|",
		"2.2||", "2.1||", "1.5|Notice|2024-01-02", "1|Start|",
	}
	if len(got) != len(want) {
		t.Fatalf("got %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("chapter %d: got %q want %q", i, got[i], want[i])
		}
	}
}

func TestUnscramble(t *testing.T) {
	const w, h = 70, 45 // not multiples of 8: edges stay put
	orig := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := range w {
		for y := range h {
			orig.Set(x, y, color.RGBA{uint8(x * 3), uint8(y * 5), uint8(x ^ y), 255})
		}
	}
	order := tileOrder("we7r", 10, 20)
	// scramble: tile order[d] of the scrambled image holds tile d of the original.
	scr := image.NewRGBA(orig.Bounds())
	draw.Draw(scr, scr.Bounds(), orig, image.Point{}, draw.Src)
	bw, bh := w/8*8/grid, h/8*8/grid
	for d, s := range order {
		r := image.Rect(s%grid*bw, s/grid*bh, s%grid*bw+bw, s/grid*bh+bh)
		draw.Draw(scr, r, orig, image.Pt(d%grid*bw, d/grid*bh), draw.Src)
	}
	var in bytes.Buffer
	png.Encode(&in, scr)
	out, err := unscramble(in.Bytes(), order, true)
	if err != nil {
		t.Fatal(err)
	}
	img, _ := png.Decode(bytes.NewReader(out))
	if !bytes.Equal(img.(*image.RGBA).Pix, orig.Pix) {
		t.Fatal("unscrambled image differs from original")
	}
}
