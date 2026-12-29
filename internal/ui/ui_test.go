package ui

import (
	"bytes"
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
)

func TestTableFits(t *testing.T) {
	rows := [][]string{
		{"MangaDex", "12", "A Very Long Title That Would Otherwise Wrap Across The Whole Terminal Width", "", ""},
		{"KManga", "3", "魔女の帽子のアトリエ", "", "-Azuki"},
	}
	var buf bytes.Buffer
	table(&buf, []string{"SOURCE", "SEEN", "TITLE", "DIR", "GROUPS"}, rows, 50)
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	if len(lines) != 3 || strings.Contains(lines[0], "DIR") {
		t.Fatalf("want 3 lines without the empty DIR column:\n%s", buf.String())
	}
	for _, l := range lines {
		if runewidth.StringWidth(l) > 50 {
			t.Errorf("%q is %d columns, wider than 50", l, runewidth.StringWidth(l))
		}
	}
	col := func(l, s string) int { return runewidth.StringWidth(l[:strings.Index(l, s)]) }
	if !strings.Contains(lines[1], "…") || col(lines[2], "-Azuki") != col(lines[0], "GROUPS") {
		t.Errorf("title not cut or columns misaligned:\n%s", buf.String())
	}
}
