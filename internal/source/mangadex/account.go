package mangadex

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/browningluke/mangathr/v3/internal/source"
)

// Prune reports whether sync should untrack manga that are no longer followed.
func (m *MangaDex) Prune() bool { return m.cfg.Account.Prune }

// Followed lists every manga the configured account follows.
func (m *MangaDex) Followed(ctx context.Context) ([]source.Manga, error) {
	if m.cfg.Account.ClientID == "" {
		return nil, source.ErrNoAccount
	}
	tok, err := m.login(ctx)
	if err != nil {
		return nil, err
	}
	const limit = 100
	var out []source.Manga
	for offset := 0; ; offset += limit {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet,
			m.api+"/user/follows/manga?limit="+strconv.Itoa(limit)+"&offset="+strconv.Itoa(offset), nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		b, err := m.http.Do(req)
		if err != nil {
			return nil, err
		}
		var res struct {
			Data  []mangaData
			Total int
		}
		if err := json.Unmarshal(b, &res); err != nil {
			return nil, err
		}
		if err := checkWindow(res.Total, "follows"); err != nil {
			return nil, err
		}
		for _, d := range res.Data {
			out = append(out, d.manga())
		}
		if offset+limit >= res.Total {
			return out, nil
		}
	}
}

// login returns a cached access token, fetching one with the personal-client
// password grant when missing or expired.
func (m *MangaDex) login(ctx context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.token != "" && time.Now().Before(m.exp) {
		return m.token, nil
	}
	a := m.cfg.Account
	form := url.Values{
		"grant_type": {"password"}, "username": {a.Username}, "password": {a.Password},
		"client_id": {a.ClientID}, "client_secret": {a.ClientSecret},
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, m.auth, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	b, err := m.http.Do(req)
	if err != nil {
		return "", errors.Join(errors.New("mangadex login failed: check sources.mangadex.account, and that the "+
			"personal API client is approved (not pending) and belongs to this account"), err)
	}
	var res struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(b, &res); err != nil || res.AccessToken == "" {
		return "", errors.New("mangadex login: no access token in response")
	}
	m.token = res.AccessToken
	// expires_in isn't documented; tokens live 15 minutes.
	life := cmp.Or(time.Duration(res.ExpiresIn)*time.Second, 15*time.Minute)
	m.exp = time.Now().Add(life - time.Minute)
	return m.token, nil
}
