// Package config loads mangathr's YAML config, applies MANGATHR_* env vars and
// --set overrides, and validates the core sections. Plugin sections (sources,
// hooks) are kept as raw yaml.Nodes and decoded by the plugins themselves.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	LogLevel string   `yaml:"logLevel"`
	Database Database `yaml:"database"`
	Download Download `yaml:"download"`
	Update   Update   `yaml:"update"`

	// Plugin sections, decoded by their owners via Decode.
	Sources map[string]yaml.Node `yaml:"sources"`
	Hooks   []yaml.Node          `yaml:"hooks"`

	// Skipped lists MANGATHR_* env vars (without the prefix) that aren't config keys.
	Skipped []string `yaml:"-"`

	secret map[string]bool // values that came from ${VAR}; masked by Redacted
}

type Database struct {
	Driver      string `yaml:"driver"`
	AutoMigrate bool   `yaml:"autoMigrate"`
	SQLite      struct {
		Path string `yaml:"path"`
	} `yaml:"sqlite"`
	Postgres Postgres `yaml:"postgres"`
}

type Postgres struct {
	Host           string `yaml:"host"`
	Port           int    `yaml:"port"`
	User           string `yaml:"user"`
	Password       string `yaml:"password"`
	DBName         string `yaml:"dbName"`
	SSLMode        string `yaml:"sslMode"`
	Opts           string `yaml:"opts"`
	CreateDatabase bool   `yaml:"createDatabase"`
}

type Download struct {
	Path           string        `yaml:"path"`
	UpdatePath     string        `yaml:"updatePath"`
	Format         string        `yaml:"format"`
	Template       string        `yaml:"template"`
	Pages          int           `yaml:"pages"`
	Retries        int           `yaml:"retries"`
	PageDelay      time.Duration `yaml:"pageDelay"`
	CleanupOnError bool          `yaml:"cleanupOnError"`
	Metadata       struct {
		Agent    string `yaml:"agent"`
		Location string `yaml:"location"`
	} `yaml:"metadata"`
	Convert Convert `yaml:"convert"`
}

// Convert runs each page through an external encoder (cjxl, avifenc, cwebp…) before it's stored.
type Convert struct {
	Command string   `yaml:"command"` // empty = off
	Args    []string `yaml:"args"`    // {in}, {out}, {threads} are substituted
	Ext     string   `yaml:"ext"`
	Inputs  []string `yaml:"inputs"` // page extensions to convert; ["*"] = all
	Workers int      `yaml:"workers"`
	Threads int      `yaml:"threads"`
	OnError string   `yaml:"onError"` // fail | keep_original
	Keep    string   `yaml:"keep"`    // always | smaller
}

type Update struct {
	Concurrency int `yaml:"concurrency"`
}

const DefaultTemplate = "{num:3} - Chapter {num}{title: - <.>}{groups: [<.>]}{converted: (<.>)}"

// Dir is mangathr's config directory: $XDG_CONFIG_HOME/mangathr, else ~/.config/mangathr.
func Dir() string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "mangathr")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "mangathr")
}

// Path is the config file path: $MANGATHR_CONFIG, else Dir()/config.
func Path() string {
	if p := os.Getenv("MANGATHR_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(Dir(), "config")
}

func Default() Config {
	var c Config
	c.LogLevel = "warn"

	c.Database.Driver = "sqlite"
	c.Database.AutoMigrate = true
	c.Database.SQLite.Path = filepath.Join(Dir(), "db.sqlite")
	c.Database.Postgres = Postgres{
		Host: "127.0.0.1", Port: 5432, User: "mangathr", DBName: "mangathr",
		SSLMode: "disable", CreateDatabase: true,
	}

	c.Download.Path = "mangathr"
	c.Download.Format = "cbz"
	c.Download.Template = DefaultTemplate
	c.Download.Pages = 2
	c.Download.Retries = 5
	c.Download.PageDelay = 50 * time.Millisecond
	c.Download.CleanupOnError = true
	c.Download.Metadata.Agent = "comicinfo"
	c.Download.Metadata.Location = "internal"
	c.Download.Convert = Convert{
		Args:    []string{"-e", "9", "--lossless_jpeg=1", "-d", "0", "--num_threads={threads}", "{in}", "{out}"},
		Ext:     ".jxl",
		Inputs:  []string{".jpg", ".png"},
		Workers: 1, Threads: 1,
		OnError: "fail", Keep: "always",
	}

	c.Update.Concurrency = 1
	return c
}

// known reports whether the lowercased key path names a field of t. Anything
// under a plugin section (a yaml.Node) counts: its owner validates it.
func known(t reflect.Type, keys []string) bool {
	for _, k := range keys {
		switch {
		case t == nodeType:
			return true
		case t.Kind() == reflect.Map:
			t = t.Elem()
		case t.Kind() == reflect.Struct:
			fields := map[string]reflect.StructField{}
			collect(t, fields)
			f, ok := fields[k]
			if !ok {
				return false
			}
			t = f.Type
		default:
			return false
		}
	}
	return true
}

var envRef = regexp.MustCompile(`\$?\$\{(\w+)\}`)

// expandEnv replaces ${VAR} in the scalar values under n with VAR from env;
// $${VAR} is a literal ${VAR}. An unset VAR is an error, so a missing Secret
// doesn't become an empty value. The args and env of exec hooks are left for
// the shell. Every value that took a variable is added to secret.
func expandEnv(n *yaml.Node, env map[string]string, secret map[string]bool) error {
	var errs []error
	if n.Kind == yaml.ScalarNode && strings.Contains(n.Value, "${") {
		took := false
		n.Value = envRef.ReplaceAllStringFunc(n.Value, func(m string) string {
			if strings.HasPrefix(m, "$$") {
				return m[1:]
			}
			v, ok := env[m[2:len(m)-1]]
			if !ok {
				errs = append(errs, fmt.Errorf("%s is not set (line %d)", m, n.Line))
			}
			took = true
			return v
		})
		if took {
			secret[n.Value] = true
			// Unquoted and now a number or bool (port: ${PORT}): retag so it decodes
			// as one. Anything else keeps !!str, so "[x: y" stays a string.
			var v any
			if n.Style == 0 && yaml.Unmarshal([]byte(n.Value), &v) == nil {
				switch v.(type) {
				case int, float64, bool:
					n.Tag = ""
				}
			}
		}
	}
	exec := false
	for i := 0; n.Kind == yaml.MappingNode && i+1 < len(n.Content); i += 2 {
		exec = exec || strings.EqualFold(n.Content[i].Value, "type") && n.Content[i+1].Value == "exec"
	}
	for i, c := range n.Content {
		if exec && i%2 == 1 && (strings.EqualFold(n.Content[i-1].Value, "args") || strings.EqualFold(n.Content[i-1].Value, "env")) {
			continue
		}
		errs = append(errs, expandEnv(c, env, secret))
	}
	return errors.Join(errs...)
}

// Load reads path (missing file = defaults), expands ${VAR} references in it,
// applies env (MANGATHR_* entries of environ) and then sets ("a.b=c"), decodes
// onto Default() and validates.
func Load(path string, sets, environ []string) (*Config, error) {
	root, err := readNode(path)
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	secret := map[string]bool{}
	if err := expandEnv(root, env, secret); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	var skipped []string
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		rest, ok := strings.CutPrefix(k, "MANGATHR_")
		switch {
		case !ok || rest == "CONFIG":
			continue
		case rest == "DATA":
			k = "download.path"
		case rest == "LOG_LEVEL":
			k = "logLevel"
		default:
			k = strings.ToLower(strings.ReplaceAll(rest, "_", "."))
			// Not a config key: e.g. Kubernetes service links for a "mangathr-postgresql"
			// Service (MANGATHR_POSTGRESQL_PORT=tcp://…), or list entries such as hooks.
			if !known(reflect.TypeFor[Config](), strings.Split(k, ".")) {
				skipped = append(skipped, rest)
				continue
			}
		}
		if err := Set(root, k, v); err != nil {
			return nil, fmt.Errorf("env %s: %w", kv[:strings.IndexByte(kv, '=')], err)
		}
	}
	for _, kv := range sets {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("--set %q: want key=value", kv)
		}
		if err := Set(root, k, v); err != nil {
			return nil, fmt.Errorf("--set %s: %w", k, err)
		}
	}

	c := Default()
	if err := Decode(root, &c); err != nil {
		if isV2(root) {
			err = errors.Join(err, errors.New("this looks like a mangathr v2 config; see MIGRATING.md for the v3 format, "+
				"or point v3 at a separate file with --config or MANGATHR_CONFIG"))
		}
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.Skipped = skipped
	c.secret = secret
	// Source names are matched case-insensitively, like every other key.
	srcs := map[string]yaml.Node{}
	for k, v := range c.Sources {
		l := strings.ToLower(k)
		if _, dup := srcs[l]; dup {
			return nil, fmt.Errorf("%s: sources.%s: set twice", path, l)
		}
		srcs[l] = v
	}
	c.Sources = srcs
	c.Database.SQLite.Path = expand(c.Database.SQLite.Path)
	c.Download.Path = expand(c.Download.Path)
	if c.Download.UpdatePath == "" {
		c.Download.UpdatePath = c.Download.Path
	}
	c.Download.UpdatePath = expand(c.Download.UpdatePath)

	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// isV2 spots the v2 layout: a top-level downloader section or hooks grouped by type.
func isV2(root *yaml.Node) bool {
	for i := 0; i+1 < len(root.Content); i += 2 {
		k, v := root.Content[i].Value, root.Content[i+1]
		if k == "downloader" || (k == "hooks" && v.Kind == yaml.MappingNode) {
			return true
		}
	}
	return false
}

func readNode(path string) (*yaml.Node, error) {
	empty := &yaml.Node{Kind: yaml.MappingNode}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(doc.Content) == 0 {
		return empty, nil
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: top level must be a mapping", path)
	}
	return doc.Content[0], nil
}

func expand(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, rest)
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

func oneOf(errs *[]error, key, v string, allowed ...string) {
	if !slices.Contains(allowed, v) {
		*errs = append(*errs, fmt.Errorf("%s: %q is not one of %s", key, v, strings.Join(allowed, ", ")))
	}
}

func (c *Config) validate() error {
	var errs []error
	oneOf(&errs, "logLevel", c.LogLevel, "debug", "info", "warn", "error", "off")
	oneOf(&errs, "database.driver", c.Database.Driver, "sqlite", "postgres")
	oneOf(&errs, "database.postgres.sslMode", c.Database.Postgres.SSLMode,
		"disable", "allow", "prefer", "require", "verify-ca", "verify-full")
	if c.Database.Driver == "postgres" && c.Database.Postgres.Password == "" {
		errs = append(errs, errors.New("database.postgres.password: required when driver is postgres"))
	}
	oneOf(&errs, "download.format", c.Download.Format, "cbz", "dir")
	oneOf(&errs, "download.metadata.location", c.Download.Metadata.Location, "internal", "external", "both")
	if c.Download.Pages < 1 {
		errs = append(errs, errors.New("download.pages: must be at least 1"))
	}
	if c.Download.Retries < 0 {
		errs = append(errs, errors.New("download.retries: must not be negative"))
	}
	if cv := c.Download.Convert; cv.Command != "" {
		joined := strings.Join(cv.Args, " ")
		if !strings.Contains(joined, "{in}") || !strings.Contains(joined, "{out}") {
			errs = append(errs, errors.New("download.convert.args: must contain {in} and {out}"))
		}
		if !strings.HasPrefix(cv.Ext, ".") {
			errs = append(errs, errors.New("download.convert.ext: must start with \".\" (e.g. .jxl)"))
		}
		if len(cv.Inputs) == 0 {
			errs = append(errs, errors.New(`download.convert.inputs: must not be empty (use ["*"] for every page)`))
		}
		for _, in := range cv.Inputs {
			if in != "*" && !strings.HasPrefix(in, ".") {
				errs = append(errs, fmt.Errorf(`download.convert.inputs: %q must be "*" or start with "."`, in))
			}
		}
		if cv.Workers < 1 || cv.Threads < 1 {
			errs = append(errs, errors.New("download.convert.workers/threads: must be at least 1"))
		}
		oneOf(&errs, "download.convert.onError", cv.OnError, "fail", "keep_original")
		oneOf(&errs, "download.convert.keep", cv.Keep, "always", "smaller")
	}
	if c.Update.Concurrency < 1 {
		errs = append(errs, errors.New("update.concurrency: must be at least 1"))
	}
	return errors.Join(errs...)
}
