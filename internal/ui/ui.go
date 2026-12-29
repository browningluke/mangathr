// Package ui holds everything that talks to the terminal: prompts (only on a
// TTY), tables, JSON output and progress bars.
package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
	"github.com/mattn/go-runewidth"
	"github.com/schollz/progressbar/v3"
	"golang.org/x/term"
)

// ErrNoTTY is returned by prompts when stdin/stdout isn't interactive.
var ErrNoTTY = errors.New("input required but not running in a terminal (use flags, or -y)")

// Interactive reports whether we can prompt the user.
func Interactive() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

// Select asks the user to pick one option; returns its index.
func Select(title string, opts []string) (int, error) {
	if !Interactive() {
		return 0, ErrNoTTY
	}
	var i int
	err := huh.NewSelect[int]().Title(title).Options(options(opts)...).Value(&i).Run()
	return i, err
}

// MultiSelect asks the user to pick any number of options; returns their indices.
func MultiSelect(title string, opts []string) ([]int, error) {
	if !Interactive() {
		return nil, ErrNoTTY
	}
	var picked []int
	ms := huh.NewMultiSelect[int]().Title(title).Options(options(opts)...).
		Filterable(true).Height(min(len(opts)+2, 20)).Value(&picked)
	err := huh.NewForm(huh.NewGroup(ms)).WithShowHelp(false).
		WithProgramOptions(tea.WithFilter(func(_ tea.Model, msg tea.Msg) tea.Msg {
			i, _ := ms.Hovered()
			return wrap(msg, i, len(opts))
		})).Run()
	return picked, err
}

// wrap turns up on the first option into end, and down on the last into home,
// so the cursor rolls over. Option values are their indices.
// ponytail: only rolls over unfiltered; a filtered list stops at its ends.
func wrap(msg tea.Msg, i, n int) tea.Msg {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return msg
	}
	switch {
	case i == 0 && k.Type == tea.KeyUp:
		return tea.KeyMsg{Type: tea.KeyEnd}
	case i == n-1 && k.Type == tea.KeyDown:
		return tea.KeyMsg{Type: tea.KeyHome}
	}
	return msg
}

// Confirm asks a yes/no question. Without a TTY it fails rather than guessing.
func Confirm(q string) (bool, error) {
	if !Interactive() {
		return false, ErrNoTTY
	}
	var ok bool
	err := huh.NewConfirm().Title(q).Value(&ok).Run()
	return ok, err
}

func options(opts []string) []huh.Option[int] {
	out := make([]huh.Option[int], len(opts))
	for i, o := range opts {
		out[i] = huh.NewOption(o, i)
	}
	return out
}

// Table writes rows aligned under headers.
func Table(w io.Writer, headers []string, rows [][]string) {
	table(w, headers, rows, Width())
}

// table aligns columns by display width (CJK-safe) and leaves out columns
// that are empty in every row. When width > 0 and the table is too wide, the
// widest columns are cut with "…" until it fits.
func table(w io.Writer, headers []string, rows [][]string, width int) {
	const gap, minCol = 2, 8
	all := append([][]string{headers}, rows...)
	for i := len(headers) - 1; i >= 0 && len(rows) > 0; i-- {
		if !slices.ContainsFunc(rows, func(r []string) bool { return r[i] != "" }) {
			for j := range all {
				all[j] = slices.Delete(slices.Clone(all[j]), i, i+1)
			}
		}
	}
	headers = all[0]
	cols := make([]int, len(headers))
	for _, r := range all {
		for i, c := range r {
			cols[i] = max(cols[i], runewidth.StringWidth(c))
		}
	}
	total := gap * (len(cols) - 1)
	for _, c := range cols {
		total += c
	}
	for width > 0 && total > width {
		widest := 0
		for i := range cols {
			if cols[i] > cols[widest] {
				widest = i
			}
		}
		if cols[widest] <= minCol {
			break // ponytail: can't shrink further; let the terminal wrap
		}
		cols[widest]--
		total--
	}
	for _, r := range all {
		var b strings.Builder
		for i, c := range r {
			c = runewidth.Truncate(c, cols[i], "…")
			if i < len(r)-1 {
				c = runewidth.FillRight(c, cols[i]+gap)
			}
			b.WriteString(c)
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}
}

// JSON writes v as indented JSON.
func JSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// Width is stdout's terminal width, or 0 when stdout isn't a terminal (logs,
// pipes, Kubernetes): then Line and PathLine never shorten anything.
func Width() int {
	w, _, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		return 0
	}
	return w
}

// Line is prefix+name+suffix, with only name shortened (its end replaced by
// "…") so the line fits the terminal. Put the fixed-width parts (status, sizes)
// in prefix and short notes in suffix; they are never cut.
func Line(prefix, name, suffix string) string {
	return fit(prefix, name, suffix, Width(), false)
}

// PathLine is Line for paths: it cuts the start of name ("…/Series/"), keeping
// the end, which is the part that tells chapters apart.
func PathLine(prefix, name, suffix string) string {
	return fit(prefix, name, suffix, Width(), true)
}

func fit(prefix, name, suffix string, width int, left bool) string {
	avail := width - runewidth.StringWidth(prefix) - runewidth.StringWidth(suffix)
	if width == 0 || runewidth.StringWidth(name) <= avail {
		return prefix + name + suffix
	}
	avail = max(avail, 1)
	if left {
		name = runewidth.TruncateLeft(name, runewidth.StringWidth(name)-avail+1, "…")
	} else {
		name = runewidth.Truncate(name, avail, "…")
	}
	return prefix + name + suffix
}

// Progress returns a bar of n steps on stderr; it draws nothing when stderr isn't a TTY.
func Progress(n int, label string) *progressbar.ProgressBar {
	fd := int(os.Stderr.Fd())
	w, _, _ := term.GetSize(fd)
	return newBar(os.Stderr, n, label, w, term.IsTerminal(fd))
}

const (
	barWidth = 20
	// barRest is what a bar draws besides its label and bar:
	// " 100% |" + "| (1234/1234) [10m10s:59m59s]".
	barRest = 36
)

// newBar draws to out, with label shortened so the line fits width columns (0 = unknown).
func newBar(out io.Writer, n int, label string, width int, visible bool) *progressbar.ProgressBar {
	if width > 0 {
		label = fit("", label, "", max(width-barWidth-barRest, 8), false)
	}
	return progressbar.NewOptions(n,
		progressbar.OptionSetWriter(out),
		progressbar.OptionSetDescription(label),
		progressbar.OptionSetWidth(barWidth),
		progressbar.OptionShowCount(),
		progressbar.OptionClearOnFinish(),
		progressbar.OptionSetVisibility(visible),
	)
}
