package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/browningluke/mangathr/v3/internal/core"
	"github.com/browningluke/mangathr/v3/internal/download"
	"github.com/browningluke/mangathr/v3/internal/source"
	"github.com/browningluke/mangathr/v3/internal/store"
	"github.com/browningluke/mangathr/v3/internal/ui"
)

func trackCmd() *cobra.Command {
	var o struct {
		dir, from        string
		all, yes         bool
		include, exclude []string
	}
	cmd := &cobra.Command{
		Use:   "track <source> <query|url|id>",
		Short: "Track a manga so update downloads its new chapters",
		Long: `Track a manga so update downloads its new chapters.

By default every chapter that exists now is marked as seen, so update only
downloads chapters released from now on. Use --from or --all to backfill.`,
		Example: `  mangathr track mangadex f9c33607-9180-4ba6-b85c-e4b5faee7192
  mangathr track mangadex "official test manga" --from 3 --exclude-group "Some Group" -y`,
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
			opts := core.TrackOpts{Dir: o.dir, Include: o.include, Exclude: o.exclude, All: o.all}
			if o.from != "" {
				f, err := strconv.ParseFloat(o.from, 64)
				if err != nil {
					return fmt.Errorf("--from: %w", err)
				}
				opts.From = &f
			}

			chs, err := a.Chapters(ctx, s, m, o.include, o.exclude)
			if err != nil {
				return err
			}
			dir := o.dir
			if dir == "" {
				dir = download.Clean(m.Title)
			}
			fmt.Fprintf(a.Out, "%s (%s, %s)\n  directory: %s\n  chapters:  %d", m.Title, s.Display, m.ID, dir, len(chs))
			if len(chs) > 0 {
				fmt.Fprintf(a.Out, " (latest: %s)", source.Label(chs[0]))
			}
			fmt.Fprintf(a.Out, "\n  groups:    %s\n  backfill:  %s\n", strings.Join(source.Groups(chs), ", "), backfill(o.all, o.from))

			if other, err := a.DirOwner(ctx, dir); err != nil {
				return err
			} else if other != "" {
				fmt.Fprintf(a.Out, "  warning:   %q already uses this directory; their chapters will mix (use --dir)\n", other)
			}

			if ok, err := confirm(o.yes, "Track this manga?"); err != nil || !ok {
				return err
			}
			if err := a.Lock(ctx); err != nil {
				return err
			}
			if _, err := a.Track(ctx, s, m, opts); err != nil {
				return err
			}
			fmt.Fprintln(a.Out, "Tracked.")
			return nil
		}),
	}
	f := cmd.Flags()
	f.StringVar(&o.dir, "dir", "", "directory name under download.updatePath (default: title)")
	f.StringArrayVar(&o.include, "group", nil, "only download chapters by this group (repeatable)")
	f.StringArrayVar(&o.exclude, "exclude-group", nil, "never download chapters by this group (repeatable)")
	f.StringVar(&o.from, "from", "", "backfill: next update downloads chapters numbered >= this")
	f.BoolVar(&o.all, "all", false, "backfill: next update downloads every chapter")
	f.BoolVarP(&o.yes, "yes", "y", false, "don't ask for confirmation")
	cmd.MarkFlagsMutuallyExclusive("from", "all")
	return cmd
}

func backfill(all bool, from string) string {
	switch {
	case all:
		return "all chapters on next update"
	case from != "":
		return "chapters >= " + from + " on next update"
	}
	return "none (only new releases)"
}

func untrackCmd() *cobra.Command {
	var src string
	var yes bool
	cmd := &cobra.Command{
		Use:   "untrack [title|id]...",
		Short: "Stop tracking manga (downloaded files are kept)",
		Long: `Stop tracking manga. Arguments match a manga ID exactly or a title
case-insensitively (substring). With no arguments, pick from a list.`,
		RunE: withApp(func(cmd *cobra.Command, args []string, a *core.App) error {
			ctx := cmd.Context()
			ms, err := a.Tracked(ctx, src, args)
			if err != nil {
				return err
			}
			if len(ms) == 0 {
				return errors.New("no tracked manga match")
			}
			if len(args) == 0 {
				if ms, err = chooseTracked(ms); err != nil || len(ms) == 0 {
					return err
				}
			}
			for _, m := range ms {
				fmt.Fprintf(a.Out, "  %s (%s)\n", m.Title, m.Source)
			}
			if ok, err := confirm(yes, fmt.Sprintf("Untrack %d manga?", len(ms))); err != nil || !ok {
				return err
			}
			if err := a.Lock(ctx); err != nil {
				return err
			}
			return a.Untrack(ctx, ms)
		}),
	}
	cmd.Flags().StringVarP(&src, "source", "s", "", "only match manga from this source")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation")
	return cmd
}

func chooseTracked(ms []*store.Manga) ([]*store.Manga, error) {
	labels := make([]string, len(ms))
	for i, m := range ms {
		labels[i] = fmt.Sprintf("%s (%s)", m.Title, m.Source)
	}
	picked, err := ui.MultiSelect("Untrack which manga?", labels)
	if errors.Is(err, ui.ErrNoTTY) {
		return nil, errors.New("name the manga to untrack (title or ID)")
	}
	var out []*store.Manga
	for _, i := range picked {
		out = append(out, ms[i])
	}
	return out, err
}

func listCmd() *cobra.Command {
	var src string
	cmd := &cobra.Command{
		Use:   "list [filter]...",
		Short: "List tracked manga",
		RunE: withApp(func(cmd *cobra.Command, args []string, a *core.App) error {
			ctx := cmd.Context()
			ms, err := a.Tracked(ctx, src, args)
			if err != nil {
				return err
			}
			db, err := a.DB(ctx)
			if err != nil {
				return err
			}
			counts, err := db.SeenCounts(ctx)
			if err != nil {
				return err
			}
			if global.json {
				type row struct {
					Source   string   `json:"source"`
					ID       string   `json:"id"`
					Title    string   `json:"title"`
					Dir      string   `json:"dir"`
					Chapters int      `json:"chapters"`
					Include  []string `json:"include,omitempty"`
					Exclude  []string `json:"exclude,omitempty"`
					Tracked  string   `json:"tracked"`
				}
				out := make([]row, len(ms))
				for i, m := range ms {
					out[i] = row{m.Source, m.MangaID, m.Title, m.Mapping, counts[m.ID],
						m.FilteredGroups, m.ExcludedGroups, m.RegisteredOn.Format("2006-01-02")}
				}
				return printJSON(out)
			}
			// DIR only shows folders that differ from the title; --json has the full rows.
			rows := make([][]string, len(ms))
			for i, m := range ms {
				var groups []string
				for _, g := range m.FilteredGroups {
					groups = append(groups, "+"+g)
				}
				for _, g := range m.ExcludedGroups {
					groups = append(groups, "-"+g)
				}
				dir := m.Mapping
				if dir == download.Clean(m.Title) {
					dir = ""
				}
				rows[i] = []string{m.Source, strconv.Itoa(counts[m.ID]), m.Title, dir, strings.Join(groups, " ")}
			}
			ui.Table(os.Stdout, []string{"SOURCE", "SEEN", "TITLE", "DIR", "GROUPS"}, rows)
			return nil
		}),
	}
	cmd.Flags().StringVarP(&src, "source", "s", "", "only list manga from this source")
	jsonFlag(cmd)
	return cmd
}
