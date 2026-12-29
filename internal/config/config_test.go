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
	c.Database.Postgres.Opts = "sslpassword=opt1"
	var h yaml.Node
	yaml.Unmarshal([]byte("webhookURL: https://secret\nheaders: {Authorization: Bearer hdr1}\nenv: {API: env1}\n"), &h)
	c.Hooks = []yaml.Node{*h.Content[0]}
	b, err := c.Redacted()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "Authorization") {
		t.Fatalf("keys should stay:\n%s", b)
	}
	if strings.Contains(string(b), "hunter2") || strings.Contains(string(b), "https://secret") ||
		strings.Contains(string(b), "hdr1") || strings.Contains(string(b), "env1") || strings.Contains(string(b), "opt1") {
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

func TestSourceKeysLowercased(t *testing.T) {
	c, err := Load(write(t, "sources:\n  MangaDex: {languages: [fr]}\n"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Sources["mangadex"]; !ok {
		t.Fatalf("sources: %v", c.Sources)
	}
}

func TestEnvReferences(t *testing.T) {
	p := write(t, "hooks:\n  - type: discord\n    webhookURL: https://x/${HOOK_ID}/go\n")
	c, err := Load(p, nil, []string{"HOOK_ID=42"})
	if err != nil {
		t.Fatal(err)
	}
	var h struct {
		WebhookURL string `yaml:"webhookURL"`
	}
	if err := c.Hooks[0].Decode(&h); err != nil || h.WebhookURL != "https://x/42/go" {
		t.Fatalf("got %q %v", h.WebhookURL, err)
	}
	if _, err := Load(p, nil, nil); err == nil || !strings.Contains(err.Error(), "${HOOK_ID}") {
		t.Fatalf("unset var: %v", err)
	}
}

func TestEnvReferencesExecEscapeAndRedact(t *testing.T) {
	p := write(t, `
hooks:
  - type: exec
    command: sh
    args: ["-c", "echo ${DEST}"]
    env: {OUT: "${DEST}"}
  - type: webhook
    url: https://x
    body: '{"token": "${TOKEN}", "lit": "$${TOKEN}"}'
`)
	c, err := Load(p, nil, []string{"TOKEN=tok123"})
	if err != nil {
		t.Fatal(err)
	}
	var ex struct {
		Args []string          `yaml:"args"`
		Env  map[string]string `yaml:"env"`
	}
	var wh struct {
		Body string `yaml:"body"`
	}
	c.Hooks[0].Decode(&ex)
	c.Hooks[1].Decode(&wh)
	if ex.Args[1] != "echo ${DEST}" || ex.Env["OUT"] != "${DEST}" {
		t.Fatalf("exec expanded: %+v", ex)
	}
	if wh.Body != `{"token": "tok123", "lit": "${TOKEN}"}` {
		t.Fatalf("body: %s", wh.Body)
	}
	b, err := c.Redacted()
	if err != nil || strings.Contains(string(b), "tok123") {
		t.Fatalf("expanded value shown:\n%s %v", b, err)
	}
}

func TestEnvReferencesTyped(t *testing.T) {
	p := write(t, "database:\n  postgres:\n    port: ${P}\n    createDatabase: ${B}\n    password: ${PW}\n")
	c, err := Load(p, nil, []string{"P=5433", "B=false", "PW=[x: y"})
	if err != nil {
		t.Fatal(err)
	}
	if pg := c.Database.Postgres; pg.Port != 5433 || pg.CreateDatabase || pg.Password != "[x: y" {
		t.Fatalf("got %+v", pg)
	}
}

func TestEnvValues(t *testing.T) {
	c, err := Load(write(t, ""), nil, []string{
		"MANGATHR_DATABASE_POSTGRES_PASSWORD=[xK9",
		"MANGATHR_LOG_LEVEL=error",
		// Service links for a "mangathr-database" Service: not a config key.
		"MANGATHR_DATABASE_PORT=tcp://10.0.0.1:5432",
		"MANGATHR_HOOKS_0_URL=x",
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.Database.Postgres.Password != "[xK9" || c.LogLevel != "error" {
		t.Fatalf("got %q %q", c.Database.Postgres.Password, c.LogLevel)
	}
	if strings.Join(c.Skipped, ",") != "DATABASE_PORT,HOOKS_0_URL" {
		t.Fatalf("skipped: %v", c.Skipped)
	}
}
