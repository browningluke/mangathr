package convert

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/browningluke/mangathr/v3/internal/config"
)

// The test binary doubles as a fake encoder: FAKE_ENCODER=<mode> <bin> <in> <out> [threads].
func TestMain(m *testing.M) {
	if mode := os.Getenv("FAKE_ENCODER"); mode != "" {
		os.Exit(fakeEncoder(mode, os.Args[len(os.Args)-3], os.Args[len(os.Args)-2], os.Args[len(os.Args)-1]))
	}
	os.Exit(m.Run())
}

func fakeEncoder(mode, in, out, threads string) int {
	b, _ := os.ReadFile(in)
	switch mode {
	case "smaller":
		os.WriteFile(out, append([]byte("t"+threads+":"), b[:len(b)/2]...), 0o644)
	case "larger":
		os.WriteFile(out, append(b, b...), 0o644)
	case "empty":
	case "fail":
		os.Stderr.WriteString("progress...\nerror: bad image\n")
		return 1
	case "slow": // concurrency probe: output is how many encoders were running at once
		dir := os.Getenv("FAKE_DIR")
		marker := filepath.Join(dir, filepath.Base(filepath.Dir(in)))
		os.WriteFile(marker, nil, 0o644)
		time.Sleep(150 * time.Millisecond)
		ents, _ := os.ReadDir(dir)
		os.Remove(marker)
		os.WriteFile(out, []byte(strconv.Itoa(len(ents))), 0o644)
	case "hang":
		time.Sleep(10 * time.Second)
	}
	return 0
}

func conv(t *testing.T, mode string, mut func(*config.Convert)) *Converter {
	t.Setenv("FAKE_ENCODER", mode)
	cfg := config.Default().Download.Convert
	cfg.Command, _ = os.Executable()
	cfg.Args = []string{"{in}", "{out}", "{threads}"}
	cfg.Threads = 3
	if mut != nil {
		mut(&cfg)
	}
	return New(cfg)
}

var page = []byte("0123456789abcdef")

func TestPage(t *testing.T) {
	for _, tc := range []struct {
		mode, onError, keep, name string
		wantName                  string
		wantErr                   bool
		want                      Stats
	}{
		{"smaller", "fail", "always", "01.jpg", "01.jxl", false, Stats{Pages: 1, Converted: 1, Before: 16, After: 11}},
		{"larger", "fail", "always", "01.jpg", "01.jxl", false, Stats{Pages: 1, Converted: 1, Before: 16, After: 32}},
		{"larger", "fail", "smaller", "01.png", "01.png", false, Stats{Pages: 1, Kept: 1, Before: 16, After: 16}},
		{"fail", "fail", "always", "01.jpg", "", true, Stats{Pages: 1, Failed: 1, Before: 16, After: 16}},
		{"empty", "fail", "always", "01.jpg", "", true, Stats{Pages: 1, Failed: 1, Before: 16, After: 16}},
		{"fail", "keep_original", "always", "01.jpg", "01.jpg", false, Stats{Pages: 1, Failed: 1, Kept: 1, Before: 16, After: 16}},
		{"smaller", "fail", "always", "01.gif", "01.gif", false, Stats{Pages: 1, Before: 16, After: 16}}, // not an input
		{"smaller", "fail", "always", "01.JXL", "01.JXL", false, Stats{Pages: 1, Before: 16, After: 16}}, // already target
	} {
		t.Run(tc.mode+"/"+tc.onError+"/"+tc.keep+"/"+tc.name, func(t *testing.T) {
			c := conv(t, tc.mode, func(c *config.Convert) { c.OnError, c.Keep = tc.onError, tc.keep })
			name, b, st, err := c.Page(context.Background(), tc.name, page)
			if (err != nil) != tc.wantErr || name != tc.wantName || st != tc.want {
				t.Fatalf("got %q %v %+v, want %q err=%v %+v", name, err, st, tc.wantName, tc.wantErr, tc.want)
			}
			if tc.mode == "fail" && tc.onError == "fail" && !strings.Contains(err.Error(), "error: bad image") {
				t.Errorf("stderr not surfaced: %v", err)
			}
			if tc.mode == "smaller" && name == "01.jxl" && !strings.HasPrefix(string(b), "t3:") {
				t.Errorf("{threads} not substituted: %q", b)
			}
		})
	}
}

func TestWildcardInputs(t *testing.T) {
	c := conv(t, "smaller", func(c *config.Convert) { c.Inputs = []string{"*"} })
	if !c.Wants("1.gif") || !c.Wants("1.bmp") || c.Wants("1.jxl") {
		t.Fatal("* should match everything but the target ext")
	}
	c = conv(t, "smaller", func(c *config.Convert) { c.Inputs = []string{".jpeg"} })
	if !c.Wants("1.jpg") {
		t.Fatal(".jpeg should match .jpg pages")
	}
}

func TestWorkersCap(t *testing.T) {
	t.Setenv("FAKE_DIR", t.TempDir())
	c := conv(t, "slow", func(c *config.Convert) { c.Workers = 2 })
	var wg sync.WaitGroup
	var mu sync.Mutex
	most := 0
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, b, _, err := c.Page(context.Background(), "p.jpg", page)
			if err != nil {
				t.Error(err)
				return
			}
			n, _ := strconv.Atoi(string(b))
			mu.Lock()
			most = max(most, n)
			mu.Unlock()
		}()
	}
	wg.Wait()
	if most != 2 {
		t.Fatalf("max concurrent encoders = %d, want 2", most)
	}
}

func TestCancelKillsEncoder(t *testing.T) {
	c := conv(t, "hang", func(c *config.Convert) { c.OnError = "keep_original" })
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, _, err := c.Page(ctx, "p.jpg", page)
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("cancel should kill the encoder and fail even with keep_original: %v after %v", err, time.Since(start))
	}
}

func TestCheckAndSummary(t *testing.T) {
	if err := New(config.Convert{Command: "definitely-not-an-encoder", Workers: 1}).Check(); err == nil ||
		!strings.Contains(err.Error(), "not found in PATH") {
		t.Fatal(err)
	}
	if New(config.Convert{}) != nil {
		t.Fatal("no command = off")
	}
	if got := (Stats{Before: 4_100_000, After: 2_600_000}).Summary(); got != "4.1 MB → 2.6 MB (-37%)" {
		t.Fatal(got)
	}
}

// The {converted} filename tag follows the output format, not the encoder.
func TestTag(t *testing.T) {
	var none *Converter
	if none.Tag() != "" {
		t.Error("conversion off should give no tag")
	}
	for ext, want := range map[string]string{".jxl": "jxl", ".avif": "avif", ".webp": "webp"} {
		cfg := config.Default().Download.Convert
		cfg.Command, cfg.Ext = "enc", ext
		if got := New(cfg).Tag(); got != want {
			t.Errorf("ext %s: tag %q, want %q", ext, got, want)
		}
	}
}
