// Package metadata renders per-chapter metadata files (ComicInfo.xml, JSON).
package metadata

import (
	"fmt"
	"slices"
	"strings"

	"github.com/browningluke/mangathr/v3/internal/source"
)

// Info is everything an agent may write about a chapter.
type Info struct {
	Series  string
	Source  string // display name
	Chapter source.Chapter
	Pages   int
}

// Agent renders one metadata file. File is its name inside the archive; Ext is
// appended to the chapter's name when written beside it (location external).
type Agent struct {
	File   string
	Ext    string
	Render func(Info) ([]byte, error)
}

var agents = map[string]Agent{}

// Register adds an agent; call from init().
func Register(name string, a Agent) { agents[name] = a }

// Get returns the named agent; "none" returns nil.
func Get(name string) (*Agent, error) {
	if name == "none" {
		return nil, nil
	}
	if a, ok := agents[name]; ok {
		return &a, nil
	}
	names := []string{"none"}
	for n := range agents {
		names = append(names, n)
	}
	slices.Sort(names)
	return nil, fmt.Errorf("download.metadata.agent: unknown %q (have: %s)", name, strings.Join(names, ", "))
}

// title is the reader-facing chapter title, e.g. "Chapter 3 - Hello".
func title(c source.Chapter) string {
	if c.Title == "" {
		return "Chapter " + c.Num
	}
	return "Chapter " + c.Num + " - " + c.Title
}
