package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"

	"github.com/browningluke/mangathr/v3/internal/core"
	"github.com/browningluke/mangathr/v3/internal/download"
	"github.com/browningluke/mangathr/v3/internal/source"
	"github.com/browningluke/mangathr/v3/internal/ui"
)

func downloadCmd() *cobra.Command {
	var o struct {
		chapters         string
		latest           int
		all, dryRun      bool
		include, exclude []string
		out              string
	}
	cmd := &cobra.Command{
		Use:   "download <source> <query|url|id>",
		Short: "Download chapters once, without tracking",
		Example: `  mangathr download mangadex "official test manga"           # pick chapters interactively
  mangathr download mangadex f9c33607-9180-4ba6-b85c-e4b5faee7192 --latest 1
  mangathr download cubari https://cubari.moe/read/gist/abc/ --chapters 1-10,12.5`,
		Args: cobra.ExactArgs(2),
		RunE: withApp(func(cmd *cobra.Command, args []string, a *core.App) error {
			ctx := cmd.Context()
			s, err := a.Source(args[0])
			if err != nil {
				return err
			}
			m, err := pickManga(ctx, s, args[1])
			if err != nil {
				return err
			}
			chs, err := a.Chapters(ctx, s, m, o.include, o.exclude)
			if err != nil {
				return err
			}
			if len(chs) == 0 {
				return fmt.Errorf("%s has no chapters (after language/group filters)", m.Title)
			}

			switch {
			case o.all:
			case o.chapters != "":
				chs, err = source.Select(chs, o.chapters)
			case o.latest > 0:
				chs = latest(chs, o.latest)
			default:
				chs, err = chooseChapters(m.Title, chs)
			}
			if err != nil {
				return err
			}
			if len(chs) == 0 {
				return errors.New("no chapters selected")
			}

			dir := o.out
			if dir == "" {
				dir = filepath.Join(a.Cfg.Download.Path, download.Clean(m.Title))
			}
			if !o.dryRun {
				if err := a.Conv.Check(); err != nil {
					return err
				}
			}
			fmt.Fprintf(a.Out, "%s: %d chapter(s) → %s\n", m.Title, len(chs), dir)
			rs := a.Download(ctx, a.Out, s, m.Title, dir, chs, core.DownloadOpts{DryRun: o.dryRun, Bars: true})
			if st, ok := core.Sizes(rs); ok {
				fmt.Fprintln(a.Out, core.SizeSummary(st))
			}
			if n := core.Failed(rs); n > 0 {
				return fmt.Errorf("%d chapter(s) failed", n)
			}
			return a.Hooks.Flush(ctx)
		}),
	}
	f := cmd.Flags()
	f.StringVarP(&o.chapters, "chapters", "c", "", "chapters to get, e.g. 1-10,12.5,20- (by number)")
	f.IntVar(&o.latest, "latest", 0, "get the N newest chapters")
	f.BoolVar(&o.all, "all", false, "get every chapter")
	f.StringArrayVar(&o.include, "group", nil, "only chapters by this scanlation group (repeatable)")
	f.StringArrayVar(&o.exclude, "exclude-group", nil, "skip chapters by this group (repeatable)")
	f.StringVarP(&o.out, "out", "o", "", "output directory (default: download.path/<title>)")
	f.BoolVar(&o.dryRun, "dry-run", false, "show what would be downloaded")
	cmd.MarkFlagsMutuallyExclusive("chapters", "latest", "all")
	return cmd
}

// latest returns the n chapters with the highest numbers (chs is newest first,
// but sources with multiple groups list the same number several times).
func latest(chs []source.Chapter, n int) []source.Chapter {
	if n <= 0 || len(chs) == 0 {
		return nil
	}
	nums := make([]float64, len(chs))
	for i, c := range chs {
		nums[i] = c.Sort
	}
	slices.Sort(nums)
	nums = slices.Compact(nums)
	lowest := nums[max(0, len(nums)-n)]
	return slices.DeleteFunc(slices.Clone(chs), func(c source.Chapter) bool { return c.Sort < lowest })
}

func chooseChapters(title string, chs []source.Chapter) ([]source.Chapter, error) {
	labels := make([]string, len(chs))
	for i, c := range chs {
		labels[i] = source.Label(c)
	}
	picked, err := ui.MultiSelect(fmt.Sprintf("%s: %d chapters (space to select, ctrl+a all, / to filter)", title, len(chs)), labels)
	if errors.Is(err, ui.ErrNoTTY) {
		return nil, errors.New("choose chapters with --chapters, --latest or --all")
	}
	var out []source.Chapter
	for _, i := range picked {
		out = append(out, chs[i])
	}
	return out, err
}

func searchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "search <source> <query>",
		Short: "Search a source and print IDs",
		Args:  cobra.ExactArgs(2),
		RunE: withApp(func(cmd *cobra.Command, args []string, a *core.App) error {
			s, err := a.Source(args[0])
			if err != nil {
				return err
			}
			res, err := s.Search(cmd.Context(), args[1])
			if err != nil {
				return err
			}
			if global.json {
				return printJSON(res)
			}
			rows := make([][]string, len(res))
			for i, m := range res {
				rows[i] = []string{m.ID, m.Title}
			}
			ui.Table(os.Stdout, []string{"ID", "TITLE"}, rows)
			return nil
		}),
	}
	jsonFlag(cmd)
	return cmd
}
