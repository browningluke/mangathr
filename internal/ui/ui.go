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
	return progressbar.NewOptions(n,
		progressbar.OptionSetWriter(os.Stderr),
		progressbar.OptionSetDescription(label),
		progressbar.OptionShowCount(),
		progressbar.OptionClearOnFinish(),
	)
}
