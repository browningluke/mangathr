// Package cubari implements the Cubari source (https://cubari.moe), which
// proxies several providers (gist, imgur, imgchest, nhentai).
package cubari

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/browningluke/mangathr/v3/internal/config"
	"github.com/browningluke/mangathr/v3/internal/httpx"
	"github.com/browningluke/mangathr/v3/internal/source"
)

func init() {
	source.Register(source.Info{Name: "cubari", Display: "Cubari", New: New})
}

type provider struct {
	link      string         // human URL prefix for a series
	re        *regexp.Regexp // direct (non-cubari) URL form; slug is the last group
	trackable bool
}

var providers = map[string]provider{
	"gist":     {link: "https://cubari.moe/read/gist", trackable: true},
	"imgchest": {link: "https://imgchest.com/p", trackable: true},
	"imgur":    {link: "https://imgur.com/a", re: regexp.MustCompile(`^(?:https?://)?imgur\.com/a/([a-zA-Z0-9]{4,8})/?$`)},
	"nhentai":  {link: "https://nhentai.net/g", re: regexp.MustCompile(`^(?:(?:https?://)?nhentai\.net/g/)?(\d{1,8})/?$`)},
}

var cubariRe = regexp.MustCompile(`^(?:https?://)?cubari\.moe/read/([^/]+)/([^/]+)`)

type Cubari struct {
	cfg  source.Common
	site string
	http *httpx.Client

	mu     sync.Mutex
	series map[string]*series // by manga ID; Chapters fills it, Pages reads it
}

func New(n *yaml.Node) (source.Source, error) {
	var c source.Common
	if err := config.Decode(n, &c); err != nil {
		return nil, fmt.Errorf("sources.cubari: %w", err)
	}
	return &Cubari{cfg: c, site: "https://cubari.moe", http: httpx.New(2, 4), series: map[string]*series{}}, nil
}

func (c *Cubari) Settings() source.Common { return c.cfg }

func (c *Cubari) CanTrack(m source.Manga) bool {
	p, _, _ := strings.Cut(m.ID, "~")
	return providers[p].trackable
}

// parse turns a query (URL) or stored ID ("provider~slug") into provider and slug.
func parse(q string) (string, string, error) {
	if p, slug, ok := strings.Cut(q, "~"); ok {
		return p, slug, checkProvider(p)
	}
	if m := cubariRe.FindStringSubmatch(q); m != nil {
		return m[1], m[2], checkProvider(m[1])
	}
	for name, p := range providers {
		if p.re != nil {
			if m := p.re.FindStringSubmatch(q); m != nil {
				return name, m[len(m)-1], nil
			}
		}
	}
	return "", "", errors.New("cubari: not a cubari/imgur/nhentai URL")
}

func checkProvider(p string) error {
	switch {
	case p == "mangasee":
		return errors.New("cubari: mangasee provider was removed (site is gone); untrack this manga")
	case p == "mangadex":
		return errors.New("cubari: use the mangadex source for MangaDex links")
	case providers[p] == (provider{}):
		return fmt.Errorf("cubari: unsupported provider %q", p)
	}
	return nil
}

type series struct {
	provider, slug string
	Title          string            `json:"title"`
	Groups         map[string]string `json:"groups"` // "1": "Group A/Group B"
	Chapters       map[string]struct {
		Volume      string                     `json:"volume"`
		Title       string                     `json:"title"`
		Groups      map[string]json.RawMessage `json:"groups"` // pages: list, imgur list, or proxy path
		ReleaseDate map[string]any             `json:"release_date"`
	} `json:"chapters"`
}

func (c *Cubari) fetch(ctx context.Context, id string) (*series, error) {
	p, slug, err := parse(id)
	if err != nil {
		return nil, err
	}
	s := &series{provider: p, slug: slug}
	if err := c.http.JSON(ctx, fmt.Sprintf("%s/read/api/%s/series/%s/", c.site, p, url.PathEscape(slug)), s); err != nil {
		return nil, err
	}
	s.Title = cmp.Or(strings.TrimSpace(s.Title), p+" "+slug) // imgur/imgchest albums can be untitled
	c.mu.Lock()
	c.series[p+"~"+slug] = s
	c.mu.Unlock()
	return s, nil
}

func (c *Cubari) Search(ctx context.Context, query string) ([]source.Manga, error) {
	m, err := c.Lookup(ctx, query)
	if err != nil {
		return nil, err
	}
	return []source.Manga{m}, nil
}

func (c *Cubari) Lookup(ctx context.Context, id string) (source.Manga, error) {
	s, err := c.fetch(ctx, id)
	if err != nil {
		return source.Manga{}, err
	}
	return source.Manga{ID: s.provider + "~" + s.slug, Title: s.Title}, nil
}

func (c *Cubari) Chapters(ctx context.Context, m source.Manga) ([]source.Chapter, error) {
	s, err := c.fetch(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	p := providers[s.provider]
	var out []source.Chapter
	for num, ch := range s.Chapters {
		link := p.link + "/" + s.slug
		title := ""
		if s.provider == "gist" {
			// Reader route is /read/gist/<slug>/<chapter>/<page>/, with "." in the chapter as "-".
			link += "/" + strings.ReplaceAll(num, ".", "-") + "/1/"
			title = ch.Title
		}
		for g := range ch.Groups {
			out = append(out, source.Chapter{
				// ID format is stored in the DB; never change it.
				ID:     strings.Join([]string{s.provider, s.slug, num, g}, "~"),
				Num:    num,
				Sort:   source.SortKey(num),
				Title:  title,
				Date:   releaseDate(ch.ReleaseDate[g]),
				URL:    link,
				Groups: []string{strings.ReplaceAll(s.Groups[g], "/", ", ")},
			})
		}
	}
	slices.SortStableFunc(out, func(a, b source.Chapter) int {
		return cmp.Or(cmp.Compare(b.Sort, a.Sort), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

func releaseDate(v any) string {
	var sec int64
	switch v := v.(type) {
	case float64:
		sec = int64(v)
	case string:
		sec, _ = strconv.ParseInt(v, 10, 64)
	}
	if sec == 0 {
		return ""
	}
	return time.Unix(sec, 0).UTC().Format(time.DateOnly)
}

func (c *Cubari) Pages(ctx context.Context, ch source.Chapter) ([]source.Page, error) {
	parts := strings.Split(ch.ID, "~")
	if len(parts) != 4 {
		return nil, fmt.Errorf("cubari: bad chapter id %q", ch.ID)
	}
	id := parts[0] + "~" + parts[1]
	c.mu.Lock()
	s := c.series[id]
	c.mu.Unlock()
	if s == nil {
		var err error
		if s, err = c.fetch(ctx, id); err != nil {
			return nil, err
		}
	}
	raw, ok := s.Chapters[parts[2]].Groups[parts[3]]
	if !ok {
		return nil, fmt.Errorf("cubari: chapter %s no longer exists", ch.ID)
	}

	urls, err := pageURLs(raw)
	if err != nil {
		return nil, err
	}
	// A proxy path (string, or list of non-URLs) points back at cubari, which returns the real list.
	if len(urls) > 0 && !strings.HasPrefix(urls[0], "http") {
		b, err := c.http.Get(ctx, c.site+urls[0], nil)
		if err != nil {
			return nil, err
		}
		if urls, err = pageURLs(b); err != nil {
			return nil, err
		}
	}
	pages := make([]source.Page, len(urls))
	for i, u := range urls {
		pages[i] = source.Page{URL: u}
	}
	return pages, nil
}

// pageURLs accepts ["url", ...], [{"src": "url"}, ...] or "proxy/path".
func pageURLs(raw []byte) ([]string, error) {
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return list, nil
	}
	var imgur []struct {
		Src string `json:"src"`
	}
	if json.Unmarshal(raw, &imgur) == nil {
		srcs := make([]string, len(imgur))
		for i, p := range imgur {
			srcs[i] = p.Src
		}
		return srcs, nil
	}
	var proxy string
	if json.Unmarshal(raw, &proxy) == nil {
		return []string{proxy}, nil
	}
	return nil, errors.New("cubari: unrecognised page list")
}
