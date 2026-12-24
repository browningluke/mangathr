package main

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/browningluke/mangathr/v3/internal/core"
	"github.com/browningluke/mangathr/v3/internal/source"
)

func syncCmd() *cobra.Command {
	var o struct {
		src           string
		prune, dryRun bool
	}
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Track the manga your source accounts follow",
		Long: `Track every manga your configured accounts follow (e.g. MangaDex follows,
or the MDLists in sources.mangadex.account.lists) that isn't tracked yet. Like track, existing chapters are marked as seen.
With --prune (or account.prune in config), manga no longer followed are untracked.`,
		Args: cobra.NoArgs,
		RunE: withApp(func(cmd *cobra.Command, _ []string, a *core.App) error {
			ctx := cmd.Context()
			var srcs []core.Src
			for _, info := range source.All() {
				if o.src != "" && info.Name != o.src {
					continue
				}
				s, _ := a.Source(info.Name)
				if _, ok := s.Source.(source.Connection); ok {
					srcs = append(srcs, s)
				}
			}
			if len(srcs) == 0 && o.src != "" {
				return fmt.Errorf("%s doesn't support sync", o.src)
			}

			var reports []core.SyncReport
			var errs []error
			for _, s := range srcs {
				prune := s.Source.(source.Connection).Prune()
				if cmd.Flags().Changed("prune") {
					prune = o.prune
				}
				r, err := a.Sync(ctx, a.Out, s, prune, o.dryRun)
				if errors.Is(err, source.ErrNoAccount) {
					if o.src != "" {
						return fmt.Errorf("%s: no account configured (sources.%s.account)", s.Name, s.Name)
					}
					continue
				}
				if err != nil {
					errs = append(errs, err)
					continue
				}
				if len(r.Errors) > 0 {
					errs = append(errs, fmt.Errorf("%s: %d manga failed", s.Name, len(r.Errors)))
				}
				reports = append(reports, r)
				fmt.Fprintf(a.Out, "%s: tracked %d, untracked %d\n", s.Name, len(r.Tracked), len(r.Untracked))
			}
			if global.json {
				if err := printJSON(reports); err != nil {
					return err
				}
			}
			if len(reports) == 0 && len(errs) == 0 {
				return errors.New("no source has an account configured")
			}
			return errors.Join(errs...)
		}),
	}
	cmd.Flags().StringVarP(&o.src, "source", "s", "", "only sync this source")
	cmd.Flags().BoolVar(&o.prune, "prune", false, "untrack manga no longer followed (default: account.prune)")
	cmd.Flags().BoolVar(&o.dryRun, "dry-run", false, "show changes without making them")
	jsonFlag(cmd)
	return cmd
}
