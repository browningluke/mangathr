package ui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
)

// Drives a real huh MultiSelect through wrap, as the program filter does.
func TestWrap(t *testing.T) {
	ms := huh.NewMultiSelect[int]().Options(options([]string{"a", "b", "c"})...).Height(5)
	var m tea.Model = huh.NewForm(huh.NewGroup(ms))
	m.Init()
	press := func(k tea.KeyType) int {
		i, _ := ms.Hovered()
		m, _ = m.Update(wrap(tea.KeyMsg{Type: k}, i, 3))
		i, _ = ms.Hovered()
		return i
	}
	for _, c := range []struct {
		k    tea.KeyType
		want int
	}{{tea.KeyUp, 2}, {tea.KeyDown, 0}, {tea.KeyDown, 1}, {tea.KeyUp, 0}} {
		if got := press(c.k); got != c.want {
			t.Fatalf("%v: hovered %d, want %d", c.k, got, c.want)
		}
	}
}
