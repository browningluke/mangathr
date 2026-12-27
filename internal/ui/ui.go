// Package ui holds everything that talks to the terminal: prompts (only on a
// TTY), tables, JSON output and progress bars.
package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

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
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(headers, "\t"))
	for _, r := range rows {
		fmt.Fprintln(tw, strings.Join(r, "\t"))
	}
	tw.Flush()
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

// Bar is a progress counter; a no-op when not on a TTY.
type Bar interface {
	Add(int) error
	Finish() error
}

type nopBar struct{}

func (nopBar) Add(int) error { return nil }
func (nopBar) Finish() error { return nil }

// Progress returns a bar of n steps on a TTY, or a no-op otherwise.
func Progress(n int, label string) Bar {
	if !term.IsTerminal(int(os.Stderr.Fd())) {
		return nopBar{}
	}
	w, _, _ := term.GetSize(int(os.Stderr.Fd()))
	return newBar(os.Stderr, n, label, w)
}

const (
	barWidth = 20
	// barRest is what a bar draws besides its label and bar:
	// " 100% |" + "| (1234/1234) [10m10s:59m59s]".
	barRest = 36
)

// newBar draws to out, with label shortened so the line fits width columns (0 = unknown).
func newBar(out io.Writer, n int, label string, width int) *progressbar.ProgressBar {
	if width > 0 {
		label = fit("", label, "", max(width-barWidth-barRest, 8), false)
	}
	return progressbar.NewOptions(n,
		progressbar.OptionSetWriter(out),
		progressbar.OptionSetDescription(label),
		progressbar.OptionSetWidth(barWidth),
		progressbar.OptionShowCount(),
		progressbar.OptionClearOnFinish(),
	)
}
