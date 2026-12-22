package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/browningluke/mangathr/v3/examples"
	"github.com/browningluke/mangathr/v3/internal/core"
	"github.com/browningluke/mangathr/v3/internal/source"
	"github.com/browningluke/mangathr/v3/internal/ui"
)

func configCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Show, create or edit the config file"}
	cmd.AddCommand(
		&cobra.Command{
			Use: "path", Short: "Print the config file path", Args: cobra.NoArgs,
			Run: func(*cobra.Command, []string) { fmt.Println(configPath()) },
		},
		&cobra.Command{
			Use: "show", Short: "Print the effective config (file + env + --set), secrets redacted", Args: cobra.NoArgs,
			RunE: withApp(func(_ *cobra.Command, _ []string, a *core.App) error {
				b, err := a.Cfg.Redacted()
				os.Stdout.Write(b)
				return err
			}),
		},
		&cobra.Command{
			Use: "init", Short: "Write a commented example config (won't overwrite)", Args: cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error {
				p := configPath()
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					return err
				}
				f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
				if errors.Is(err, os.ErrExist) {
					return fmt.Errorf("%s already exists", p)
				}
				if err != nil {
					return err
				}
				defer f.Close()
				_, err = f.Write(examples.Config)
				fmt.Println("Wrote", p)
				return err
			},
		},
		&cobra.Command{
			Use: "edit", Short: "Open the config in $EDITOR and validate it on save", Args: cobra.NoArgs,
			RunE: func(*cobra.Command, []string) error { return edit(configPath()) },
		},
	)
	return cmd
}

func edit(p string) error {
	editor := cmp.Or(os.Getenv("VISUAL"), os.Getenv("EDITOR"), "vi")
	for {
		// The editor value may carry flags ("code --wait"), so let the shell split it.
		cmd := exec.Command("sh", "-c", editor+` "$0"`, p)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return err
		}
		_, err := load()
		if err == nil {
			fmt.Println("Config is valid.")
			return nil
		}
		fmt.Fprintf(os.Stderr, "Config is invalid:\n%v\n", err)
		if again, cerr := ui.Confirm("Edit again?"); cerr != nil || !again {
			return errors.New("config left invalid")
		}
	}
}

func sourcesCmd() *cobra.Command {
	return &cobra.Command{
		Use: "sources", Short: "List available sources and what they support", Args: cobra.NoArgs,
		RunE: withApp(func(_ *cobra.Command, _ []string, a *core.App) error {
			var rows [][]string
			for _, info := range source.All() {
				s, _ := a.Source(info.Name)
				caps := []string{"search", "download"}
				if _, ok := s.Source.(source.Trackable); ok {
					caps = append(caps, "track (some)")
				} else {
					caps = append(caps, "track")
				}
				if _, ok := s.Source.(source.Connection); ok {
					caps = append(caps, "sync")
				}
				rows = append(rows, []string{info.Name, strings.Join(caps, ", ")})
			}
			ui.Table(os.Stdout, []string{"SOURCE", "SUPPORTS"}, rows)
			return nil
		}),
	}
}
