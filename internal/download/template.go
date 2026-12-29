package download

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/browningluke/mangathr/v3/internal/source"
)

var blockRe = regexp.MustCompile(`\{(\w+)(?::([^}]*))?\}`)

// Name renders a filename template. Blocks are {var} or {var:prefix<.>suffix};
// the block disappears when var is empty. {num:N} zero-pads the integer part.
// Vars: source, manga, num, lang, title, groups, and converted: the converted
// pages' extension without the dot ("jxl"), empty unless at least one page was converted.
func Name(tmpl, src, manga string, c source.Chapter, converted string) string {
	return Clean(render(tmpl, map[string]string{
		"source":    src,
		"manga":     manga,
		"num":       c.Num,
		"lang":      c.Lang,
		"title":     c.Title,
		"groups":    strings.Join(c.Groups, ", "),
		"converted": converted,
	}))
}

// ConvertedBlock renders only tmpl's {converted…} blocks, e.g. " (jxl)" for
// "…{converted: (<.>)}"; empty when tmpl has none. Used by convert --rename.
func ConvertedBlock(tmpl, converted string) string {
	var out string
	for _, b := range blockRe.FindAllString(tmpl, -1) {
		if blockRe.FindStringSubmatch(b)[1] == "converted" {
			out += render(b, map[string]string{"converted": converted})
		}
	}
	return out
}

// Tagged is stem with block (from ConvertedBlock) appended, which is how
// convert --rename names a chapter. Unlike Clean(stem+block), a long stem is
// shortened rather than the block cut off.
func Tagged(stem, block string) string {
	// ponytail: a stem over the cap loses its end, " [id]" suffix included; rename still never overwrites.
	block = unsafeRe.ReplaceAllString(block, "")
	for len(stem)+len(block) > maxName {
		_, size := utf8.DecodeLastRuneInString(stem)
		stem = stem[:len(stem)-size]
	}
	return Clean(stem + block)
}

// HasTag reports whether stem already carries block: at its end, or just
// before a trailing " [id]", where download puts it for a chapter that needed a suffix.
func HasTag(stem, block string) bool {
	if i := strings.LastIndex(stem, " ["); i >= 0 && strings.HasSuffix(stem, "]") && strings.HasSuffix(stem[:i], block) {
		return true
	}
	return strings.HasSuffix(stem, block)
}

func render(tmpl string, vars map[string]string) string {
	return blockRe.ReplaceAllStringFunc(tmpl, func(block string) string {
		m := blockRe.FindStringSubmatch(block)
		v, known := vars[m[1]]
		switch {
		case !known:
			return block
		case v == "":
			return ""
		case m[2] == "":
			return v
		}
		if n, err := strconv.Atoi(m[2]); err == nil && m[1] == "num" {
			return pad(v, n)
		}
		return strings.ReplaceAll(m[2], "<.>", v)
	})
}

// pad zero-pads the integer part of a chapter number: pad("2.5", 3) = "002.5".
func pad(num string, n int) string {
	i, frac, _ := strings.Cut(num, ".")
	if len(i) < n {
		i = strings.Repeat("0", n-len(i)) + i
	}
	if frac != "" {
		return i + "." + frac
	}
	return i
}

const maxName = 200

var unsafeRe = regexp.MustCompile(`[<>:"\\|/?*\x00-\x1f]`)

// Clean makes s safe as a single path element on every OS. It is also how
// a tracked manga's directory (DB Mapping) is derived from its title.
// Names are capped at maxName bytes (filesystems allow 255; extensions need room).
func Clean(s string) string {
	s = strings.TrimSpace(unsafeRe.ReplaceAllString(s, ""))
	for len(s) > maxName {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return strings.TrimRight(s, ". ")
}
