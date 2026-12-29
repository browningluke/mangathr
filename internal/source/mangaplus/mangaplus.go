// Package mangaplus implements the MangaPlus source (https://mangaplus.shueisha.co.jp).
package mangaplus

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"gopkg.in/yaml.v3"

	"github.com/browningluke/mangathr/v3/internal/config"
	"github.com/browningluke/mangathr/v3/internal/httpx"
	"github.com/browningluke/mangathr/v3/internal/source"
	pb "github.com/browningluke/mangathr/v3/internal/source/mangaplus/proto"
)

func init() {
	source.Register(source.Info{Name: "mangaplus", Display: "MangaPlus", New: New})
}

const (
	site      = "https://mangaplus.shueisha.co.jp"
	userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"
)

// languages maps config names to the API enum and an ISO code.
var languages = map[string]struct {
	enum pb.Language
	iso  string
}{
	"english":    {pb.Language_ENGLISH, "en"},
	"spanish":    {pb.Language_SPANISH, "es"},
	"french":     {pb.Language_FRENCH, "fr"},
	"indonesian": {pb.Language_INDONESIAN, "id"},
	"portuguese": {pb.Language_PORTUGUESE_BR, "pt-br"},
	"russian":    {pb.Language_RUSSIAN, "ru"},
	"thai":       {pb.Language_THAI, "th"},
}

type Config struct {
	source.Common `yaml:",inline"`
	Language      string `yaml:"language"`
	Quality       string `yaml:"quality"`
	Split         bool   `yaml:"split"`
}

type MangaPlus struct {
	cfg   Config
	api   string
	http  *httpx.Client
	token string
}

func New(n *yaml.Node) (source.Source, error) {
	c := Config{Language: "english", Quality: "super_high"}
	if err := config.Decode(n, &c); err != nil {
		return nil, fmt.Errorf("sources.mangaplus: %w", err)
	}
	if _, ok := languages[c.Language]; !ok {
		return nil, fmt.Errorf("sources.mangaplus.language: unknown %q", c.Language)
	}
	if c.Quality != "super_high" && c.Quality != "high" && c.Quality != "low" {
		return nil, fmt.Errorf("sources.mangaplus.quality: %q is not one of super_high, high, low", c.Quality)
	}
	tok := make([]byte, 16)
	rand.Read(tok)
	return &MangaPlus{
		cfg: c, api: "https://jumpg-webapi.tokyo-cdn.com/api",
		http: httpx.New(2, 4), token: fmt.Sprintf("%x-%x-%x-%x-%x", tok[:4], tok[4:6], tok[6:8], tok[8:10], tok[10:]),
	}, nil
}

func (m *MangaPlus) Settings() source.Common { return m.cfg.Common }

func (m *MangaPlus) call(ctx context.Context, path string, q url.Values, referer string) (*pb.SuccessResult, error) {
	h := http.Header{
		"Origin":        {site},
		"Referer":       {site + referer},
		"User-Agent":    {userAgent},
		"Session-Token": {m.token},
	}
	b, err := m.http.Get(ctx, m.api+path+"?"+q.Encode(), h)
	if err != nil {
		return nil, err
	}
	var res pb.Response
	if err := proto.Unmarshal(b, &res); err != nil {
		return nil, fmt.Errorf("mangaplus %s: %w", path, err)
	}
	if res.GetSuccess() == nil {
		return nil, fmt.Errorf("mangaplus %s: error response", path)
	}
	return res.GetSuccess(), nil
}

var titleIDRe = regexp.MustCompile(`^(?:.*/titles/)?(\d+)/?$`)

func (m *MangaPlus) Search(ctx context.Context, query string) ([]source.Manga, error) {
	if id := titleIDRe.FindStringSubmatch(query); id != nil {
		mg, err := m.Lookup(ctx, id[1])
		if err != nil {
			return nil, err
		}
		return []source.Manga{mg}, nil
	}
	res, err := m.call(ctx, "/title_list/allV2", nil, "/manga_list/all")
	if err != nil {
		return nil, err
	}
	lang := languages[m.cfg.Language].enum
	var out []source.Manga
	for _, g := range res.GetAllTitlesViewV2().GetAllTitlesGroup() {
		if !strings.Contains(strings.ToLower(g.GetTheTitle()), strings.ToLower(query)) {
			continue
		}
		for _, t := range g.GetTitles() {
			if t.GetLanguage() == lang {
				out = append(out, source.Manga{ID: strconv.FormatUint(uint64(t.GetTitleId()), 10), Title: t.GetName()})
				break
			}
		}
	}
	return out, nil
}

func (m *MangaPlus) detail(ctx context.Context, id string) (*pb.TitleDetailView, error) {
	res, err := m.call(ctx, "/title_detailV3", url.Values{"title_id": {id}}, "/titles/"+id)
	if err != nil {
		return nil, err
	}
	if res.GetTitleDetailView() == nil {
		return nil, fmt.Errorf("mangaplus: title %s not found", id)
	}
	return res.GetTitleDetailView(), nil
}

func (m *MangaPlus) Lookup(ctx context.Context, id string) (source.Manga, error) {
	d, err := m.detail(ctx, id)
	if err != nil {
		return source.Manga{}, err
	}
	return source.Manga{ID: id, Title: d.GetTitle().GetName()}, nil
}

func (m *MangaPlus) Chapters(ctx context.Context, mg source.Manga) ([]source.Chapter, error) {
	d, err := m.detail(ctx, mg.ID)
	if err != nil {
		return nil, err
	}
	var iso string // empty for a language newer than the proto
	for _, l := range languages {
		if l.enum == d.GetTitle().GetLanguage() {
			iso = l.iso
		}
	}
	var out []source.Chapter
	for _, b := range d.GetChapters() {
		out = append(out, chapters(b.GetFirstChapterList(), iso)...)
		out = append(out, chapters(b.GetLastChapterList(), iso)...)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 { // API is oldest-first
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

var subTitleRe = regexp.MustCompile(`.+?\d.? (\w.+?)$`)

func chapters(list []*pb.Chapter, iso string) []source.Chapter {
	out := make([]source.Chapter, len(list))
	for i, c := range list {
		n := chapterNum(list, i)
		title := c.GetSubTitle()
		if m := subTitleRe.FindStringSubmatch(title); m != nil {
			title = m[1]
		}
		id := strconv.FormatUint(uint64(c.GetChapterId()), 10)
		out[i] = source.Chapter{
			ID: id, Num: strconv.FormatFloat(n, 'f', -1, 64), Sort: n, Title: title, Lang: iso,
			URL: site + "/viewer/" + id, Groups: []string{"MangaPlus"},
		}
	}
	return out
}

// chapterNum parses "#012"; extras without a number sit 0.5 after/before their neighbour.
func chapterNum(list []*pb.Chapter, i int) float64 {
	parse := func(j int) (float64, bool) {
		if j < 0 || j >= len(list) {
			return 0, false
		}
		f, err := strconv.ParseFloat(strings.TrimPrefix(list[j].GetName(), "#"), 64)
		return f, err == nil
	}
	if f, ok := parse(i); ok {
		return f
	}
	if f, ok := parse(i - 1); ok {
		return f + 0.5
	}
	if f, ok := parse(i + 1); ok {
		return f - 0.5
	}
	return 0
}

func (m *MangaPlus) Pages(ctx context.Context, c source.Chapter) ([]source.Page, error) {
	split := "no"
	if m.cfg.Split {
		split = "yes"
	}
	res, err := m.call(ctx, "/manga_viewer",
		url.Values{"chapter_id": {c.ID}, "split": {split}, "img_quality": {m.cfg.Quality}}, "/viewer/"+c.ID)
	if err != nil {
		return nil, err
	}
	var pages []source.Page
	for _, p := range res.GetMangaViewer().GetPages() {
		mp := p.GetPage()
		if mp == nil {
			continue // ads / last-page banners
		}
		page := source.Page{URL: mp.GetImageUrl()}
		if k := mp.GetEncryptionKey(); k != "" {
			key, err := hex.DecodeString(k)
			if err != nil || len(key) == 0 {
				return nil, fmt.Errorf("mangaplus: bad encryption key for chapter %s", c.ID)
			}
			page.Decode = func(b []byte) ([]byte, error) {
				out := make([]byte, len(b))
				for i := range b {
					out[i] = b[i] ^ key[i%len(key)]
				}
				return out, nil
			}
		}
		pages = append(pages, page)
	}
	return pages, nil
}
