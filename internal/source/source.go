// Package source defines what a manga source is, the registry sources add
// themselves to, and the chapter helpers every source used to reimplement.
package source

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

type Manga struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type Chapter struct {
	ID     string   `json:"id"`
	Num    string   `json:"num"`
	Title  string   `json:"title,omitempty"` // without "Chapter N"
	Lang   string   `json:"lang,omitempty"`  // ISO 639-1
	Date   string   `json:"date,omitempty"`  // yyyy-mm-dd
	URL    string   `json:"url,omitempty"`
	Groups []string `json:"groups,omitempty"`
	Sort   float64  `json:"-"`
}

// Page is one image. Fetch, if set, downloads it instead of a plain GET of URL
// (e.g. to report the fetch), retrying up to retries times (download.retries). Decode, if set, transforms the downloaded bytes (e.g. decryption).
type Page struct {
	URL    string
	Fetch  func(ctx context.Context, retries int) ([]byte, error)
	Decode func([]byte) ([]byte, error)
}

// Source is a site mangathr can download from. Implementations must be safe
// for concurrent use (update -j checks several manga at once).
type Source interface {
	// Search returns candidates for a free-text query, URL or ID.
	Search(ctx context.Context, query string) ([]Manga, error)
	// Lookup resolves a stored manga ID, failing if it no longer exists.
	Lookup(ctx context.Context, id string) (Manga, error)
	// Chapters lists every chapter, newest first, with source-level filters (language, rating) applied.
	Chapters(ctx context.Context, m Manga) ([]Chapter, error)
	Pages(ctx context.Context, c Chapter) ([]Page, error)
	// Settings returns the options every source shares.
	Settings() Common
}

// Trackable is optionally implemented by sources where only some manga can be tracked.
type Trackable interface {
	CanTrack(m Manga) bool
}

// Connection is optionally implemented by sources with account sync.
type Connection interface {
	// Followed lists manga the configured account follows (or the source's configured
	// lists). ErrNoAccount if neither is set.
	Followed(ctx context.Context) ([]Manga, error)
	// Prune reports whether unfollowed manga should be untracked by default.
	Prune() bool
}

var ErrNoAccount = fmt.Errorf("no account configured")

// Common is embedded (yaml:",inline") in every source's config.
type Common struct {
	Template string `yaml:"template"` // overrides download.template
	Groups   struct {
		Include []string `yaml:"include"`
		Exclude []string `yaml:"exclude"`
	} `yaml:"groups"`
}

// Info describes a registered source. Display is the name stored in the
// database's Manga.Source column and must never change.
type Info struct {
	Name    string
	Display string
	New     func(cfg *yaml.Node) (Source, error) // cfg may be nil
}

var registry []Info

// Register adds a source; call from the source package's init().
func Register(i Info) { registry = append(registry, i) }

// All returns registered sources sorted by name.
func All() []Info {
	out := slices.Clone(registry)
	slices.SortFunc(out, func(a, b Info) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Find matches name or display name case-insensitively.
func Find(name string) (Info, error) {
	for _, i := range registry {
		if strings.EqualFold(i.Name, name) || strings.EqualFold(i.Display, name) {
			return i, nil
		}
	}
	names := make([]string, 0, len(registry))
	for _, i := range All() {
		names = append(names, i.Name)
	}
	return Info{}, fmt.Errorf("unknown source %q (have: %s)", name, strings.Join(names, ", "))
}
