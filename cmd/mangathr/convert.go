package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/browningluke/mangathr/v3/internal/convert"
	"github.com/browningluke/mangathr/v3/internal/core"
)

func convertCmd() *cobra.Command {
	var o core.ConvertOpts
	cmd := &cobra.Command{
		Use:   "convert <path>...",
		Short: "Re-encode pages of chapters already downloaded (download.convert)",
		Long: `Run the pages of existing chapters through download.convert's encoder.
Paths can be cbz files, chapter directories, or folders to search for them.
Each chapter is rebuilt beside the original and only replaces it on success;
pages already in the target format are left alone, so re-running is safe.
By default a chapter keeps its name. With --rename, every chapter that ends up
with at least one page in the target format (converted now or earlier) gets
download.template's {converted} block appended to its name, unless it already
ends with it (e.g. "… [Group].cbz" → "… [Group] (jxl).cbz").
The paths given are always resolved, but symlinks found inside them are skipped
unless --follow-symlinks (-L) is set.`,
		Args: cobra.MinimumNArgs(1),
		RunE: withApp(func(cmd *cobra.Command, args []string, a *core.App) error {
			rs, err := a.Convert(cmd.Context(), a.Out, args, o)
			if err != nil {
				return err
			}
			if global.json {
				if err := printJSON(rs); err != nil {
					return err
				}
			}
			var total convert.Stats
			failed := 0
			for _, r := range rs {
				total.Add(r.Size)
				if r.Err != "" {
					failed++
				}
			}
			switch {
			case o.DryRun:
			case total.Pages == 0:
				fmt.Fprintf(a.Out, "\n%d chapter(s), nothing left to convert\n", len(rs))
			default:
				fmt.Fprintf(a.Out, "\n%d chapter(s). %s\n", len(rs), core.SizeSummary(total))
			}
			if failed > 0 {
				return fmt.Errorf("%d of %d chapter(s) failed", failed, len(rs))
			}
			return cmd.Context().Err()
		}),
	}
	cmd.Flags().BoolVar(&o.DryRun, "dry-run", false, "show what would be converted")
	cmd.Flags().BoolVarP(&o.FollowSymlinks, "follow-symlinks", "L", false, "search symlinked folders and convert symlinked cbz files at their target")
	cmd.Flags().BoolVar(&o.Rename, "rename", false, "tag chapters holding target-format pages with the {converted} template block")
	jsonFlag(cmd)
	return cmd
}
