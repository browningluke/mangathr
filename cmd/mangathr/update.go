package main

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/browningluke/mangathr/v3/internal/core"
)

func updateCmd() *cobra.Command {
	var o struct {
		jobs         int
		dryRun, sync bool
	}
	cmd := &cobra.Command{
		Use:   "update [title|id]...",
		Short: "Download new chapters of tracked manga",
		Long: `Check tracked manga for new chapters and download them into download.updatePath.
Arguments limit the run to matching manga (ID, or title substring).
With --sync, runs mangathr sync first (account.prune applies); a sync failure
doesn't stop the update, but makes the command fail at the end.
Exits non-zero if any manga or chapter failed.`,
		RunE: withApp(func(cmd *cobra.Command, args []string, a *core.App) error {
			ctx := cmd.Context()
			var synced []core.SyncReport
			var syncErr error
			if o.sync {
				if synced, syncErr = syncAll(ctx, a, "", nil, o.dryRun); syncErr != nil {
					syncErr = fmt.Errorf("sync: %w", syncErr)
					fmt.Fprintf(a.Out, "✗ %v\n", syncErr)
				}
				fmt.Fprintln(a.Out)
			}
			ms, err := a.Tracked(ctx, "", args)
			if err != nil {
				return errors.Join(syncErr, err)
			}
			if len(ms) == 0 {
				if len(args) > 0 {
					return errors.Join(syncErr, errors.New("no tracked manga match"))
				}
				fmt.Fprintln(a.Out, "Nothing tracked yet; see mangathr track --help.")
				return syncErr
			}
			jobs := o.jobs
			if jobs == 0 {
				jobs = a.Cfg.Update.Concurrency
			}

			if !o.dryRun {
				if err := a.Conv.Check(); err != nil {
					return errors.Join(syncErr, err)
				}
			}
			reports := a.Update(ctx, ms, jobs, o.dryRun)
			flushErr := a.Hooks.Flush(ctx)

			var found, got, failed int
			for _, r := range reports {
				found += r.New
				got += len(r.Results) - core.Failed(r.Results)
				if r.Failed() {
					failed++
				}
			}
			if global.json {
				var out any = reports
				if o.sync {
					out = map[string]any{"sync": synced, "update": reports}
				}
				if err := printJSON(out); err != nil {
					return err
				}
			} else {
				verb := "downloaded"
				if o.dryRun {
					verb = "would download"
				}
				fmt.Fprintf(a.Out, "\nChecked %d, found %d new, %s %d, %d with errors\n", len(reports), found, verb, got, failed)
				var all []core.Result
				for _, r := range reports {
					all = append(all, r.Results...)
				}
				if st, ok := core.Sizes(all); ok {
					fmt.Fprintln(a.Out, core.SizeSummary(st))
				}
			}
			if failed > 0 {
				return errors.Join(syncErr, fmt.Errorf("%w (%d manga)", core.ErrFailures, failed), flushErr)
			}
			return errors.Join(syncErr, ctx.Err(), flushErr)
		}),
	}
	cmd.Flags().IntVarP(&o.jobs, "jobs", "j", 0, "manga to check in parallel (default update.concurrency)")
	cmd.Flags().BoolVar(&o.dryRun, "dry-run", false, "show what would be downloaded; change nothing")
	cmd.Flags().BoolVar(&o.sync, "sync", false, "run mangathr sync first (track newly followed/listed manga)")
	jsonFlag(cmd)
	return cmd
}
