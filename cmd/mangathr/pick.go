package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/browningluke/mangathr/v3/internal/core"
	"github.com/browningluke/mangathr/v3/internal/source"
	"github.com/browningluke/mangathr/v3/internal/ui"
)

// pickManga searches and returns exactly one manga, prompting on a TTY if ambiguous.
func pickManga(ctx context.Context, s core.Src, query string) (source.Manga, error) {
	res, err := s.Search(ctx, query)
	if err != nil {
		return source.Manga{}, err
	}
	switch len(res) {
	case 0:
		return source.Manga{}, fmt.Errorf("no results for %q on %s", query, s.Name)
	case 1:
		return res[0], nil
	}
	labels := make([]string, len(res))
	for i, m := range res {
		labels[i] = m.Title + "  (" + m.ID + ")"
	}
	i, err := ui.Select(fmt.Sprintf("%d results for %q", len(res), query), labels)
	if errors.Is(err, ui.ErrNoTTY) {
		return source.Manga{}, fmt.Errorf("%d results for %q; re-run with one of these IDs:\n  %s",
			len(res), query, strings.Join(labels, "\n  "))
	}
	if err != nil {
		return source.Manga{}, err
	}
	return res[i], nil
}

// confirm asks unless yes is set; without a TTY it requires -y.
func confirm(yes bool, q string) (bool, error) {
	if yes {
		return true, nil
	}
	ok, err := ui.Confirm(q)
	if errors.Is(err, ui.ErrNoTTY) {
		return false, errors.New("confirmation required: re-run with -y")
	}
	return ok, err
}
