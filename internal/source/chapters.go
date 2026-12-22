package source

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// FilterGroups keeps chapters with a group in include (if any given) and drops
// chapters with a group in exclude. Matching is case-insensitive.
func FilterGroups(chs []Chapter, include, exclude []string) []Chapter {
	has := func(c Chapter, set []string) bool {
		return slices.ContainsFunc(c.Groups, func(g string) bool {
			return slices.ContainsFunc(set, func(s string) bool { return strings.EqualFold(g, s) })
		})
	}
	var out []Chapter
	for _, c := range chs {
		if (len(include) == 0 || has(c, include)) && !has(c, exclude) {
			out = append(out, c)
		}
	}
	return out
}

// Unseen returns chapters whose ID is not in seen.
func Unseen(chs []Chapter, seen map[string]bool) []Chapter {
	var out []Chapter
	for _, c := range chs {
		if !seen[c.ID] {
			out = append(out, c)
		}
	}
	return out
}

// Groups returns the distinct group names across chs, sorted.
func Groups(chs []Chapter) []string {
	var out []string
	for _, c := range chs {
		for _, g := range c.Groups {
			if !slices.Contains(out, g) {
				out = append(out, g)
			}
		}
	}
	slices.Sort(out)
	return out
}

// Select picks chapters by a spec like "1-10,12.5,20-" (ranges inclusive, open-ended allowed).
func Select(chs []Chapter, spec string) ([]Chapter, error) {
	type rng struct{ lo, hi float64 }
	var rs []rng
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		lo, hi, isRange := strings.Cut(part, "-")
		var r rng
		var err error
		if r.lo, err = num(lo, 0); err != nil {
			return nil, fmt.Errorf("chapter spec %q: %w", part, err)
		}
		r.hi = r.lo
		if isRange {
			if r.hi, err = num(hi, 1e18); err != nil {
				return nil, fmt.Errorf("chapter spec %q: %w", part, err)
			}
		}
		rs = append(rs, r)
	}
	var out []Chapter
	for _, c := range chs {
		if slices.ContainsFunc(rs, func(r rng) bool { return c.Sort >= r.lo && c.Sort <= r.hi }) {
			out = append(out, c)
		}
	}
	return out, nil
}

func num(s string, empty float64) (float64, error) {
	if s = strings.TrimSpace(s); s == "" {
		return empty, nil
	}
	return strconv.ParseFloat(s, 64)
}

var leadingNum = regexp.MustCompile(`^\d+(?:\.\d+)?`)

// SortKey turns a chapter number into a sortable float. Sources publish odd
// numbers ("69.69.69", "12a"); those sort by their leading number, else 0.
func SortKey(num string) float64 {
	f, err := strconv.ParseFloat(num, 64)
	if err != nil {
		f, _ = strconv.ParseFloat(leadingNum.FindString(strings.TrimSpace(num)), 64)
	}
	return f
}

// Label is how a chapter is shown in prompts and logs.
func Label(c Chapter) string {
	s := "Chapter " + c.Num
	if c.Title != "" {
		s += " - " + c.Title
	}
	if c.Lang != "" {
		s += " (" + c.Lang + ")"
	}
	if len(c.Groups) > 0 {
		s += " [" + strings.Join(c.Groups, ", ") + "]"
	}
	return s
}
