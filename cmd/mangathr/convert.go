package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/browningluke/mangathr/v3/internal/convert"
	"github.com/browningluke/mangathr/v3/internal/core"
)

func convertCmd() *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "convert <path>...",
		Short: "Re-encode pages of chapters already downloaded (download.convert)",
		Long: `Run the pages of existing chapters through download.convert's encoder.
Paths can be cbz files, chapter directories, or folders to search for them.
Each chapter is rebuilt beside the original and only replaces it on success;
pages already in the target format are left alone, so re-running is safe.`,
		Args: cobra.MinimumNArgs(1),
		RunE: withApp(func(cmd *cobra.Command, args []string, a *core.App) error {
			rs, err := a.Convert(cmd.Context(), a.Out, args, dryRun)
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
			case dryRun:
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
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show what would be converted")
	jsonFlag(cmd)
	return cmd
}
