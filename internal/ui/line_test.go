package ui

import (
	"regexp"
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
)

func TestFit(t *testing.T) {
	for _, c := range []struct {
		prefix, name, suffix string
		width                int
		left                 bool
		want                 string
	}{
		{"  ✓ ", "Chapter 1", "", 0, false, "  ✓ Chapter 1"},                                  // not a terminal: untouched
		{"  ✓ ", "Chapter 1", "", 80, false, "  ✓ Chapter 1"},                                 // fits
		{"  ✓ ", "Chapter 256 - What Does It Matter?", "", 20, false, "  ✓ Chapter 256 - W…"}, // name cut, prefix kept
		{"  - ", "Chapter 256 - What", "  (on disk)", 24, false, "  - Chapter …  (on disk)"},
		{"", "/data/library/Official Test Manga/", "", 20, true, "…fficial Test Manga/"}, // path: keep the end
		{"  ✓ ", "ダンダダン 第256話", "", 14, false, "  ✓ ダンダダ…"},                              // wide runes count 2 columns
	} {
		got := fit(c.prefix, c.name, c.suffix, c.width, c.left)
		if got != c.want {
			t.Errorf("fit(%q, %d) = %q, want %q", c.name, c.width, got, c.want)
		}
		if c.width > 0 && runewidth.StringWidth(got) > c.width {
			t.Errorf("%q is %d columns, wider than %d", got, runewidth.StringWidth(got), c.width)
		}
	}
}

// A bar, including whatever it writes to clear itself, never exceeds the width.
func TestBarFits(t *testing.T) {
	const width = 70
	widest := func(width int) int {
		var buf strings.Builder
		b := newBar(&buf, 1234, "  Chapter 3 - Definitely Not Designed to Break The Reader (or Tachi, or Paper) (en)", width, true)
		for range 1234 {
			b.Add(1)
		}
		b.Finish()
		ansi := regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
		most := 0
		for _, seg := range strings.Split(ansi.ReplaceAllString(buf.String(), ""), "\r") {
			most = max(most, runewidth.StringWidth(seg))
		}
		return most
	}
	if w := widest(width); w > width {
		t.Fatalf("bar is %d columns, wider than %d", w, width)
	}
	if w := widest(0); w <= width { // control: untrimmed, the same label overflows
		t.Fatalf("control: untrimmed bar is only %d columns", w)
	}
}

func TestBarInvisible(t *testing.T) {
	var buf strings.Builder
	b := newBar(&buf, 3, "x", 80, false)
	b.Add(3)
	b.Finish()
	if buf.Len() != 0 {
		t.Fatalf("invisible bar wrote %q", buf.String())
	}
}
