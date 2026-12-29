// Package mangadex implements the MangaDex source (https://mangadex.org).
package mangadex

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
	"gopkg.in/yaml.v3"

	"github.com/browningluke/mangathr/v3/internal/config"
	"github.com/browningluke/mangathr/v3/internal/httpx"
	"github.com/browningluke/mangathr/v3/internal/source"
)

func init() {
	source.Register(source.Info{Name: "mangadex", Display: "Mangadex", New: New})
}

type Config struct {
	source.Common `yaml:",inline"`
	Languages     []string `yaml:"languages"`
	Ratings       []string `yaml:"ratings"`
	DataSaver     bool     `yaml:"dataSaver"`
	Account       Account  `yaml:"account"`
}

type Account struct {
	ClientID     string `yaml:"clientId"`
	ClientSecret string `yaml:"clientSecret"`
	Username     string `yaml:"username"`
	Password     string `yaml:"password"`
	Prune        bool   `yaml:"prune"`
	// Lists (MDList IDs or URLs): when set, sync uses these lists instead of follows.
	Lists []string `yaml:"lists"`
}

type MangaDex struct {
	cfg    Config
	api    string
	auth   string        // token endpoint
	http   *httpx.Client // ~5 req/s global API limit
	atHome *httpx.Client // at-home/server is limited to 40/min
	images *httpx.Client // page images; reports each fetch to MangaDex@Home

	mu    sync.Mutex
	token string
	exp   time.Time
}

func New(n *yaml.Node) (source.Source, error) {
	c := Config{Languages: []string{"en"}, Ratings: []string{"safe", "suggestive", "erotica"}}
	if err := config.Decode(n, &c); err != nil {
		return nil, fmt.Errorf("sources.mangadex: %w", err)
	}
	for _, r := range c.Ratings {
		if !slices.Contains(allRatings, r) {
			return nil, fmt.Errorf("sources.mangadex.ratings: unknown rating %q", r)
		}
	}
	for i, l := range c.Account.Lists {
		if c.Account.Lists[i] = uuidRe.FindString(l); c.Account.Lists[i] == "" {
			return nil, fmt.Errorf("sources.mangadex.account.lists: %q is not an MDList ID or URL", l)
		}
	}
	atHome := httpx.New(0, 4)
	atHome.Limiter = rate.NewLimiter(rate.Every(1500*time.Millisecond), 40)
	// ponytail: page fetches retry here (download.retries doesn't reach sources), on the same
	// server. MangaDex suggests asking at-home/server for a new one after a failure instead.
	images := httpx.New(0, 5)
	images.HTTP.Transport = reporter{next: http.DefaultTransport, url: "https://api.mangadex.network/report"}
	return &MangaDex{
		cfg:    c,
		api:    "https://api.mangadex.org",
		auth:   "https://auth.mangadex.org/realms/mangadex/protocol/openid-connect/token",
		http:   httpx.New(4, 4),
		atHome: atHome,
		images: images,
	}, nil
}

func (m *MangaDex) Settings() source.Common { return m.cfg.Common }

// allRatings: the feed defaults to excluding pornographic, so name every rating explicitly.
var allRatings = []string{"safe", "suggestive", "erotica", "pornographic"}

var uuidRe = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

type mangaData struct {
	ID         string `json:"id"`
	Attributes struct {
		Title     map[string]string   `json:"title"`
		AltTitles []map[string]string `json:"altTitles"`
	} `json:"attributes"`
}

func (d mangaData) manga() source.Manga {
	t := d.Attributes.Title
	title := t["en"]
	if title == "" {
		for _, alt := range d.Attributes.AltTitles {
			if alt["en"] != "" {
				title = alt["en"]
				break
			}
		}
	}
	if title == "" {
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if len(keys) > 0 {
			title = t[keys[0]]
		}
	}
	return source.Manga{ID: d.ID, Title: title}
}

func (m *MangaDex) Search(ctx context.Context, query string) ([]source.Manga, error) {
	if id := uuidRe.FindString(query); id != "" {
		if strings.Contains(query, "/chapter/") {
			var err error
			if id, err = m.chapterManga(ctx, id); err != nil {
				return nil, err
			}
		}
		mg, err := m.Lookup(ctx, id)
		if err != nil {
			return nil, err
		}
		return []source.Manga{mg}, nil
	}
	q := url.Values{"title": {query}, "limit": {"25"}, "order[relevance]": {"desc"}}
	q["contentRating[]"] = m.cfg.Ratings
	var res struct{ Data []mangaData }
	if err := m.http.JSON(ctx, m.api+"/manga?"+q.Encode(), &res); err != nil {
		return nil, err
	}
	out := make([]source.Manga, len(res.Data))
	for i, d := range res.Data {
		out[i] = d.manga()
	}
	return out, nil
}

// chapterManga returns the ID of the manga a chapter belongs to.
func (m *MangaDex) chapterManga(ctx context.Context, id string) (string, error) {
	var res struct {
		Data struct{ Relationships []struct{ ID, Type string } }
	}
	if err := m.http.JSON(ctx, m.api+"/chapter/"+url.PathEscape(id), &res); err != nil {
		return "", err
	}
	for _, r := range res.Data.Relationships {
		if r.Type == "manga" {
			return r.ID, nil
		}
	}
	return "", fmt.Errorf("mangadex: chapter %s has no manga", id)
}

func (m *MangaDex) Lookup(ctx context.Context, id string) (source.Manga, error) {
	var res struct{ Data mangaData }
	if err := m.http.JSON(ctx, m.api+"/manga/"+url.PathEscape(id), &res); err != nil {
		return source.Manga{}, err
	}
	return res.Data.manga(), nil
}

type feedChapter struct {
	ID         string `json:"id"`
	Attributes struct {
		Title              string `json:"title"`
		Chapter            string `json:"chapter"`
		TranslatedLanguage string `json:"translatedLanguage"`
		Pages              int    `json:"pages"`
		CreatedAt          string `json:"createdAt"`
	} `json:"attributes"`
	Relationships []struct {
		Type       string `json:"type"`
		Attributes struct {
			Name string `json:"name"`
		} `json:"attributes"`
	} `json:"relationships"`
}

func (m *MangaDex) Chapters(ctx context.Context, mg source.Manga) ([]source.Chapter, error) {
	const limit = 500
	q := url.Values{
		"limit":          {strconv.Itoa(limit)},
		"order[chapter]": {"desc"},
		"includes[]":     {"scanlation_group"},
		// Skip chapters that can't be downloaded: external-only, empty, or scheduled for the future.
		"includeExternalUrl":     {"0"},
		"includeEmptyPages":      {"0"},
		"includeFuturePublishAt": {"0"},
	}
	q["translatedLanguage[]"] = m.cfg.Languages
	// ratings only filter search: a manga picked by ID, URL or sync gets its chapters whatever its rating.
	q["contentRating[]"] = allRatings

	var out []source.Chapter
	for offset := 0; ; offset += limit {
		q.Set("offset", strconv.Itoa(offset))
		var res struct {
			Data  []feedChapter
			Total int
		}
		if err := m.http.JSON(ctx, m.api+"/manga/"+url.PathEscape(mg.ID)+"/feed?"+q.Encode(), &res); err != nil {
			return nil, err
		}
		if err := checkWindow(res.Total, "chapters"); err != nil {
			return nil, err
		}
		for _, d := range res.Data {
			if d.Attributes.Pages > 0 { // 0 = unreadable (external or empty); would fail every update
				out = append(out, chapter(d))
			}
		}
		if offset+limit >= res.Total {
			return out, nil
		}
	}
}

// The API rejects requests with offset+limit > 10,000.
const maxWindow = 10_000

// ponytail: fail rather than paginate around the cap; no real list is this long.
// Upgrade path: split the query (e.g. by translatedLanguage[] or createdAtSince).
func checkWindow(total int, what string) error {
	if total > maxWindow {
		return fmt.Errorf("mangadex: %d %s exceeds the API's %d-item limit", total, what, maxWindow)
	}
	return nil
}

func chapter(d feedChapter) source.Chapter {
	a := d.Attributes
	num := a.Chapter
	if num == "" {
		num = "0" // oneshots
	}
	var groups []string
	for _, r := range d.Relationships {
		if r.Type == "scanlation_group" {
			groups = append(groups, r.Attributes.Name)
		}
	}
	return source.Chapter{
		ID: d.ID, Num: num, Sort: source.SortKey(num), Title: a.Title, Lang: a.TranslatedLanguage,
		Date: dateOf(a.CreatedAt), URL: "https://mangadex.org/chapter/" + d.ID, Groups: groups,
	}
}

func dateOf(ts string) string {
	if len(ts) >= 10 {
		return ts[:10]
	}
	return ""
}

func (m *MangaDex) Pages(ctx context.Context, c source.Chapter) ([]source.Page, error) {
	var res struct {
		BaseURL string `json:"baseUrl"`
		Chapter struct {
			Hash      string   `json:"hash"`
			Data      []string `json:"data"`
			DataSaver []string `json:"dataSaver"`
		} `json:"chapter"`
	}
	if err := m.atHome.JSON(ctx, m.api+"/at-home/server/"+url.PathEscape(c.ID), &res); err != nil {
		return nil, err
	}
	kind, files := "data", res.Chapter.Data
	if m.cfg.DataSaver {
		kind, files = "data-saver", res.Chapter.DataSaver
	}
	pages := make([]source.Page, len(files))
	for i, f := range files {
		u := strings.Join([]string{res.BaseURL, kind, res.Chapter.Hash, f}, "/")
		pages[i] = source.Page{URL: u, Fetch: func(ctx context.Context) ([]byte, error) { return m.images.Get(ctx, u, nil) }}
	}
	return pages, nil
}
