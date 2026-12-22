// Command mangathr downloads manga chapters and keeps tracked series up to date.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/browningluke/mangathr/v3/internal/config"
	"github.com/browningluke/mangathr/v3/internal/core"
	"github.com/browningluke/mangathr/v3/internal/httpx"
	_ "github.com/browningluke/mangathr/v3/internal/source/all"
	"github.com/browningluke/mangathr/v3/internal/ui"
)

// Set via -ldflags "-X main.version=... -X main.commit=...".
var (
	version = "dev"
	commit  = "none"
)

var global struct {
	config   string
	sets     []string
	logLevel string
	json     bool // set by commands that support --json
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	httpx.UserAgent = "mangathr/" + version

	err := root().ExecuteContext(ctx)
	switch {
	case err == nil:
	case errors.Is(err, context.Canceled):
		fmt.Fprintln(os.Stderr, "interrupted")
		os.Exit(130)
	default:
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func root() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "mangathr",
		Short:         "Download manga chapters and keep tracked series up to date",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       version + " (" + commit + ")",
	}
	f := cmd.PersistentFlags()
	f.StringVar(&global.config, "config", "", "config file (default $MANGATHR_CONFIG, else $XDG_CONFIG_HOME/mangathr/config)")
	f.StringArrayVar(&global.sets, "set", nil, "override a config value, e.g. --set download.format=dir (repeatable)")
	f.StringVarP(&global.logLevel, "log-level", "l", "", "debug|info|warn|error|off (default from config: warn)")

	cmd.AddCommand(downloadCmd(), searchCmd(), trackCmd(), untrackCmd(), listCmd(),
		updateCmd(), syncCmd(), convertCmd(), configCmd(), sourcesCmd())
	return cmd
}

func configPath() string {
	if global.config != "" {
		return global.config
	}
	return config.Path()
}

// load reads config and builds the app. Commands that need neither (config path) skip it.
func load() (*core.App, error) {
	cfg, err := config.Load(configPath(), global.sets, os.Environ())
	if err != nil {
		return nil, err
	}
	level := global.logLevel
	if level == "" {
		level = cfg.LogLevel
	}
	setLogLevel(level)

	var out io.Writer = os.Stdout
	if global.json {
		out = io.Discard
	}
	return core.New(cfg, out)
}

func setLogLevel(s string) {
	levels := map[string]slog.Level{"debug": slog.LevelDebug, "info": slog.LevelInfo,
		"warn": slog.LevelWarn, "error": slog.LevelError, "off": slog.LevelError + 100}
	l, ok := levels[strings.ToLower(s)]
	if !ok {
		l = slog.LevelWarn
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: l})))
}

// withApp wraps a command body with app setup/teardown.
func withApp(run func(cmd *cobra.Command, args []string, a *core.App) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		a, err := load()
		if err != nil {
			return err
		}
		defer a.Close()
		return run(cmd, args, a)
	}
}

func jsonFlag(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&global.json, "json", false, "print machine-readable JSON")
}

func printJSON(v any) error { return ui.JSON(os.Stdout, v) }
