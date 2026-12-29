// Package kmanga implements the K MANGA source (https://kmanga.kodansha.com).
// Request signing and page unscrambling follow the site's web client.
package kmanga

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/browningluke/mangathr/v3/internal/config"
	"github.com/browningluke/mangathr/v3/internal/httpx"
	"github.com/browningluke/mangathr/v3/internal/source"
)

func init() {
	source.Register(source.Info{Name: "kmanga", Display: "KManga", New: New})
}

const (
	site      = "https://kmanga.kodansha.com"
	userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"
)

type Config struct {
	source.Common `yaml:",inline"`
	Lossless      bool `yaml:"lossless"` // unscrambled pages as PNG instead of JPEG q95
}

type KManga struct {
	cfg  Config
	api  string
	http *httpx.Client
}

func New(n *yaml.Node) (source.Source, error) {
	var c Config
	if err := config.Decode(n, &c); err != nil {
		return nil, fmt.Errorf("sources.kmanga: %w", err)
	}
	return &KManga{cfg: c, api: "https://api.kmanga.kodansha.com", http: httpx.New(2, 4)}, nil
}

func (k *KManga) Settings() source.Common { return k.cfg.Common }

func hex256(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func hex512(s string) string { h := sha512.Sum512([]byte(s)); return hex.EncodeToString(h[:]) }

// sign computes X-Kmanga-Hash over the request's parameters and the birthday cookie.
func sign(params url.Values, birthday, expires string) string {
	keys := slices.Sorted(func(yield func(string) bool) {
		for k := range params {
			if !yield(k) {
				return
			}
		}
	})
	parts := make([]string, len(keys))
	for i, key := range keys {
		parts[i] = hex256(key) + "_" + hex512(params.Get(key))
	}
	return hex512(hex256(strings.Join(parts, ",")) + hex256(birthday) + "_" + hex512(expires))
}

// call GETs path?params, or POSTs params as a form when post is set, and decodes JSON into v.
func (k *KManga) call(ctx context.Context, path string, params url.Values, post bool, v any) error {
	// Logged out by design (client id 0, adult "birthday"); paid chapters are out of scope.
	birthday, expires := "2000-01", strconv.FormatInt(time.Now().Add(10*365*24*time.Hour).Unix(), 10)
	var req *http.Request
	var err error
	if post {
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, k.api+path, strings.NewReader(params.Encode()))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	} else {
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, k.api+path+"?"+params.Encode(), nil)
	}
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Origin", site)
	req.Header.Set("Referer", site+"/")
	req.Header.Set("X-Kmanga-Platform", "3")
	req.Header.Set("X-Kmanga-Client-Id", "0")
	req.Header.Set("X-Kmanga-Is-Crawler", "false")
	req.Header.Set("X-Kmanga-Hash", sign(params, birthday, expires))
	b, err := k.http.Do(req)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("kmanga %s: %w", path, err)
	}
	return nil
}

type title struct {
	ID       int    `json:"title_id"`
	Name     string `json:"title_name"`
	Episodes []int  `json:"episode_id_list"`
}

var (
	titleURLRe = regexp.MustCompile(`/title/(\d+)(?:[/?#].*)?$`)
	digitsRe   = regexp.MustCompile(`^\d+$`)
)

func (k *KManga) Search(ctx context.Context, query string) ([]source.Manga, error) {
	query = strings.TrimSpace(query)
	if id := titleURLRe.FindStringSubmatch(query); id != nil {
		mg, err := k.Lookup(ctx, id[1])
		if err != nil {
			return nil, err
		}
		return []source.Manga{mg}, nil
	}
	if digitsRe.MatchString(query) {
		// A bare number may be an ID or a title ("1122: For a Happy Marriage").
		// Unknown IDs answer 500, so try once without retries, then search.
		quick := *k
		quick.http = &httpx.Client{HTTP: k.http.HTTP, Limiter: k.http.Limiter}
		if mg, err := quick.Lookup(ctx, query); err == nil {
			return []source.Manga{mg}, nil
		}
	}
	var res struct {
		Titles []title `json:"title_list"`
	}
	if err := k.call(ctx, "/search/title", url.Values{"keyword": {query}, "limit": {"99999"}}, false, &res); err != nil {
		return nil, err
	}
	out := make([]source.Manga, len(res.Titles))
	for i, t := range res.Titles {
		out[i] = source.Manga{ID: strconv.Itoa(t.ID), Title: t.Name}
	}
	return out, nil
}

func (k *KManga) detail(ctx context.Context, id string) (title, error) {
	var res struct {
		Title *title `json:"web_title"`
	}
	if err := k.call(ctx, "/web/title/detail", url.Values{"title_id": {id}}, false, &res); err != nil {
		return title{}, err
	}
	if res.Title == nil || res.Title.Name == "" {
		return title{}, fmt.Errorf("kmanga: title %s not found", id)
	}
	return *res.Title, nil
}

func (k *KManga) Lookup(ctx context.Context, id string) (source.Manga, error) {
	t, err := k.detail(ctx, id)
	if err != nil {
		return source.Manga{}, err
	}
	return source.Manga{ID: id, Title: t.Name}, nil
}

type episode struct {
	ID      int     `json:"episode_id"`
	TitleID int     `json:"title_id"`
	Name    string  `json:"episode_name"`
	Start   string  `json:"start_time"` // "2024-01-02 15:04:05"
	Point   int     `json:"point"`
	Badge   int     `json:"badge"`
	Rental  *string `json:"rental_finish_time"`
	Index   int     `json:"index"`
}

// locked episodes cost points; the viewer refuses them without a rental.
func (e episode) locked() bool { return e.Point > 0 && e.Badge != 3 && e.Rental == nil }

func (k *KManga) Chapters(ctx context.Context, mg source.Manga) ([]source.Chapter, error) {
	t, err := k.detail(ctx, mg.ID)
	if err != nil {
		return nil, err
	}
	list := make([]string, len(t.Episodes))
	for i, id := range t.Episodes {
		list[i] = strconv.Itoa(id)
	}
	var res struct {
		Episodes []episode `json:"episode_list"`
	}
	if err := k.call(ctx, "/episode/list", url.Values{"episode_id_list": {strings.Join(list, ",")}}, true, &res); err != nil {
		return nil, err
	}
	sort.SliceStable(res.Episodes, func(i, j int) bool { return res.Episodes[i].Index < res.Episodes[j].Index })
	var out []source.Chapter
	last := 0.0 // last parsed number; extras hang off it so they don't drift
	for _, e := range res.Episodes {
		c, ok := chapter(e, last)
		if ok {
			last = c.Sort
		}
		// Locked (paid) episodes are skipped; they show up as new once free.
		if !e.locked() {
			out = append(out, c)
		}
	}
	slices.Reverse(out) // newest first
	return out, nil
}

// "Chapter 12", "Ep. 3.5", "#08", "Chapter 97(2)", "Chapter 167 Part 1",
// "CHAPTER 288 X (PART 1)", "Chapter 41 X PART 1" → 12, 3.5, 8, 97.2, 167.1, 288.1, 41.1.
var (
	numRe  = regexp.MustCompile(`(?i)^(?:(?:chapter|ch|episode|ep)\.?\s*|#)?(\d+(?:\.\d+)?)(?:\s*[(（](\d+)[)）]|\s+part\s*(\d+))?[:.\-–\s]*(.*)$`)
	partRe = regexp.MustCompile(`(?i)\bpart\s*(\d+)[)）]?$`)
)

// chapter numbers e from its name; ok is false for unnumbered episodes
// (notices, extras), which sit 0.5 after last.
func chapter(e episode, last float64) (c source.Chapter, ok bool) {
	c = source.Chapter{
		ID: strconv.Itoa(e.ID), Lang: "en", Groups: []string{"KManga"},
		URL:  fmt.Sprintf("%s/title/%d/episode/%d", site, e.TitleID, e.ID),
		Sort: last + 0.5, Title: e.Name,
	}
	c.Num = strconv.FormatFloat(c.Sort, 'f', -1, 64)
	if len(e.Start) >= 10 {
		c.Date = e.Start[:10]
	}
	m := numRe.FindStringSubmatch(strings.TrimSpace(e.Name))
	if m == nil {
		return c, false
	}
	f, _ := strconv.ParseFloat(m[1], 64)
	c.Num, c.Title = strconv.FormatFloat(f, 'f', -1, 64), m[4]
	part := m[2] + m[3]
	if p := partRe.FindStringSubmatch(c.Title); part == "" && p != nil {
		part = p[1]
	}
	if part != "" && !strings.Contains(c.Num, ".") {
		c.Num += "." + part
	}
	c.Sort, _ = strconv.ParseFloat(c.Num, 64)
	return c, true
}

func (k *KManga) Pages(ctx context.Context, c source.Chapter) ([]source.Page, error) {
	var res struct {
		Pages   []string `json:"page_list"`
		Seed    string   `json:"scramble_seed"`
		TitleID int      `json:"title_id"`
		EpID    int      `json:"episode_id"`
	}
	if err := k.call(ctx, "/web/episode/viewer", url.Values{"episode_id": {c.ID}}, false, &res); err != nil {
		if httpx.IsStatus(err, http.StatusBadRequest) {
			return nil, fmt.Errorf("kmanga: chapter %s is locked (paid): %w", c.ID, err)
		}
		return nil, err
	}
	pages := make([]source.Page, len(res.Pages))
	for i, u := range res.Pages {
		pages[i] = source.Page{URL: u}
		if res.Seed != "" {
			order := tileOrder(res.Seed, res.TitleID, res.EpID)
			pages[i].Decode = func(b []byte) ([]byte, error) { return unscramble(b, order, k.cfg.Lossless) }
		}
	}
	return pages, nil
}

const grid = 4

// tileOrder returns, for each destination tile, the source tile to copy from.
func tileOrder(seed string, titleID, episodeID int) [grid * grid]int {
	charset := "h4xm9bqz1p"
	if titleID%2 == 0 {
		charset = "we7ru3ty8i"
	}
	var n uint64
	for _, r := range seed {
		i := strings.IndexRune(charset, r)
		if i < 0 {
			break
		}
		n = n*10 + uint64(i)
	}
	s := uint32(n) ^ (uint32(titleID) + uint32(episodeID))
	type pair struct {
		key uint32
		src int
	}
	var pairs [grid * grid]pair
	for i := range pairs {
		s ^= s << 13
		s ^= s >> 17
		s ^= s << 5
		pairs[i] = pair{s, i}
	}
	sort.SliceStable(pairs[:], func(i, j int) bool { return pairs[i].key < pairs[j].key })
	var order [grid * grid]int
	for dst, p := range pairs {
		order[dst] = p.src
	}
	return order
}

// unscramble reassembles the 4×4 tile grid. Tiles aren't aligned to JPEG blocks,
// so the page is re-encoded: JPEG q95 (about the original size) or PNG (~4.5×).
func unscramble(b []byte, order [grid * grid]int, lossless bool) ([]byte, error) {
	src, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("kmanga: decode page: %w", err)
	}
	r := src.Bounds()
	dst := image.NewRGBA(r)
	draw.Draw(dst, r, src, r.Min, draw.Src) // edges outside the grid stay in place
	bw, bh := r.Dx()/8*8/grid, r.Dy()/8*8/grid
	for d, s := range order {
		dp := r.Min.Add(image.Pt(d%grid*bw, d/grid*bh))
		sp := r.Min.Add(image.Pt(s%grid*bw, s/grid*bh))
		draw.Draw(dst, image.Rectangle{dp, dp.Add(image.Pt(bw, bh))}, src, sp, draw.Src)
	}
	var out bytes.Buffer
	if lossless {
		err = png.Encode(&out, dst)
	} else {
		err = jpeg.Encode(&out, dst, &jpeg.Options{Quality: 95})
	}
	return out.Bytes(), err
}
