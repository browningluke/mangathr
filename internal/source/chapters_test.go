package source

import (
	"slices"
	"testing"
)

func ids(chs []Chapter) []string {
	var out []string
	for _, c := range chs {
		out = append(out, c.ID)
	}
	return out
}

var chs = []Chapter{
	{ID: "a", Num: "3", Sort: 3, Groups: []string{"Alpha"}},
	{ID: "b", Num: "2.5", Sort: 2.5, Groups: []string{"Beta", "Alpha"}},
	{ID: "c", Num: "2", Sort: 2, Groups: []string{"Beta"}},
	{ID: "d", Num: "1", Sort: 1},
}

func TestFilterGroups(t *testing.T) {
	for _, tc := range []struct {
		inc, exc []string
		want     []string
	}{
		{nil, nil, []string{"a", "b", "c", "d"}},
		{[]string{"alpha"}, nil, []string{"a", "b"}},
		{nil, []string{"Beta"}, []string{"a", "d"}},
		{[]string{"Alpha"}, []string{"beta"}, []string{"a"}},
	} {
		if got := ids(FilterGroups(chs, tc.inc, tc.exc)); !slices.Equal(got, tc.want) {
			t.Errorf("inc=%v exc=%v: got %v want %v", tc.inc, tc.exc, got, tc.want)
		}
	}
}

func TestUnseenAndGroups(t *testing.T) {
	if got := ids(Unseen(chs, map[string]bool{"a": true, "c": true})); !slices.Equal(got, []string{"b", "d"}) {
		t.Errorf("unseen: %v", got)
	}
	if got := Groups(chs); !slices.Equal(got, []string{"Alpha", "Beta"}) {
		t.Errorf("groups: %v", got)
	}
}

func TestSelect(t *testing.T) {
	for spec, want := range map[string][]string{
		"1":       {"d"},
		"2-3":     {"a", "b", "c"},
		"2.5,1":   {"b", "d"},
		"2.5-":    {"a", "b"},
		"-2":      {"c", "d"},
		" 3 , 1 ": {"a", "d"},
	} {
		got, err := Select(chs, spec)
		if err != nil || !slices.Equal(ids(got), want) {
			t.Errorf("%q: got %v %v want %v", spec, ids(got), err, want)
		}
	}
	if _, err := Select(chs, "x-2"); err == nil {
		t.Error("bad spec should fail")
	}
}

func TestLabel(t *testing.T) {
	c := Chapter{Num: "4", Title: "Hi", Lang: "fr", Groups: []string{"G1", "G2"}}
	if got := Label(c); got != "Chapter 4 - Hi (fr) [G1, G2]" {
		t.Error(got)
	}
}

func TestSortKey(t *testing.T) {
	for in, want := range map[string]float64{"12": 12, "2.5": 2.5, "69.69.69": 69.69, "12a": 12, "Extra": 0, "": 0} {
		if got := SortKey(in); got != want {
			t.Errorf("%q: %v", in, got)
		}
	}
}
