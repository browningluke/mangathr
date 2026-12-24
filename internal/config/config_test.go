package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func write(t *testing.T, s string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDefaultsWhenMissing(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "nope"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Database.Driver != "sqlite" || c.Download.Template != DefaultTemplate || c.Download.PageDelay != 50*time.Millisecond {
		t.Fatalf("bad defaults: %+v", c)
	}
	if c.Download.UpdatePath != c.Download.Path || !filepath.IsAbs(c.Download.Path) {
		t.Fatalf("paths: %q %q", c.Download.Path, c.Download.UpdatePath)
	}
}

func TestFileEnvSetPrecedence(t *testing.T) {
	p := write(t, `
database:
  postgres:
    dbName: fromfile
download:
  pages: 3
  pageDelay: 1s
sources:
  mangadex:
    languages: [en]
`)
	env := []string{
		"MANGATHR_DATABASE_POSTGRES_DBNAME=fromenv",
		"MANGATHR_DATABASE_POSTGRES_SSLMODE=require", // key absent from file: canonicalised on decode
		"MANGATHR_DATA=/tmp/data",
		"MANGATHR_CONFIG=ignored",
		// Kubernetes service links for a "mangathr-postgresql" / "mangathr" Service: not config.
		"MANGATHR_POSTGRESQL_PORT=tcp://10.0.0.1:5432",
		"MANGATHR_POSTGRESQL_PORT_5432_TCP_PORT=5432",
		"MANGATHR_SERVICE_HOST=10.0.0.2",
		"MANGATHR_PORT=tcp://10.0.0.2:80",
		"MANGATHR_LOGLEVEL=debug",
		"HOME=/x",
	}
	sets := []string{"download.pages=4", "sources.mangadex.languages=[en, fr]"}
	c, err := Load(p, sets, env)
	if err != nil {
		t.Fatal(err)
	}
	if c.LogLevel != "debug" {
		t.Fatalf("logLevel from env: %q", c.LogLevel)
	}
	if c.Database.Postgres.DBName != "fromenv" || c.Database.Postgres.SSLMode != "require" {
		t.Fatalf("env not applied: %+v", c.Database.Postgres)
	}
	if c.Download.Pages != 4 || c.Download.PageDelay != time.Second || c.Download.Path != "/tmp/data" {
		t.Fatalf("download: %+v", c.Download)
	}
	var md struct {
		Languages []string `yaml:"languages"`
	}
	n := c.Sources["mangadex"]
	if err := Decode(&n, &md); err != nil || strings.Join(md.Languages, ",") != "en,fr" {
		t.Fatalf("sources: %v %v", md, err)
	}
}

func TestValidationCollectsAll(t *testing.T) {
	p := write(t, "database: {driver: postgres}\ndownload: {format: rar, pages: 0}\n")
	_, err := Load(p, nil, nil)
	if err == nil {
		t.Fatal("want error")
	}
	for _, want := range []string{"database.postgres.password", "download.format", "download.pages"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
}

func TestUnknownKeyAndBadYAML(t *testing.T) {
	if _, err := Load(write(t, "downlaod: {}\n"), nil, nil); err == nil {
		t.Error("typo key should fail")
	}
	if _, err := Load(write(t, "a: [\n"), nil, nil); err == nil {
		t.Error("bad yaml should fail")
	}
}

func TestRedacted(t *testing.T) {
	c := Default()
	c.Database.Postgres.Password = "hunter2"
	c.Hooks = []yaml.Node{{Kind: yaml.MappingNode, Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Value: "webhookURL"}, {Kind: yaml.ScalarNode, Value: "https://secret"},
	}}}
	b, err := c.Redacted()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "hunter2") || strings.Contains(string(b), "https://secret") {
		t.Fatalf("not redacted:\n%s", b)
	}
}

func TestV2ConfigHint(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config")
	os.WriteFile(p, []byte("downloader:\n  output: {zip: true}\nhooks:\n  discord: []\n"), 0o644)
	if _, err := Load(p, nil, nil); err == nil || !strings.Contains(err.Error(), "MIGRATING.md") {
		t.Fatalf("want v2 hint, got %v", err)
	}
}
