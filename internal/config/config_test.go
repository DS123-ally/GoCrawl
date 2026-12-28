package config

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSeedFiles(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first URLs.txt")
	second := filepath.Join(dir, "second.txt")
	if err := os.WriteFile(first, []byte("\uFEFF# Starting URLs\r\n\r\n  https://example.com/a#fragment  \r\n# ignored\r\nhttps://example.com/b?q=1,2\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("https://example.org/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse([]string{"--url", "https://example.net/", "--seed-file", first, "--seeds", "https://example.edu/", "--seed-file", second}, io.Discard)
	want := []string{"https://example.net/", "https://example.com/a#fragment", "https://example.com/b?q=1,2", "https://example.edu/", "https://example.org/"}
	if err != nil || !reflect.DeepEqual(cfg.Seeds, want) {
		t.Fatalf("seeds=%v err=%v", cfg.Seeds, err)
	}
}

func TestSeedFileErrors(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name    string
		content string
		want    string
	}{
		{"empty", "# no URLs\n\n", "at least one seed URL"},
		{"invalid", "https://example.com\nftp://example.org\n", "invalid seed URL"},
		{"long line", strings.Repeat("x", 128*1024), "read seed file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name+".txt")
			if err := os.WriteFile(path, []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := Parse([]string{"--seed-file", path}, io.Discard)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err=%v, want %q", err, tc.want)
			}
		})
	}
	path := filepath.Join(dir, "missing.txt")
	if _, err := Parse([]string{"--seed-file", path}, io.Discard); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("missing file error lost path: %v", err)
	}
}

func TestParseRepeatableSeedsAndDefaults(t *testing.T) {
	cfg, err := Parse([]string{"--url", "https://example.com", "--url", "https://example.org"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg.Seeds, []string{"https://example.com", "https://example.org"}) {
		t.Fatalf("unexpected seeds: %v", cfg.Seeds)
	}
	if cfg.Workers != 5 || cfg.MaxDepth != 3 || cfg.MaxPages != 100 || cfg.Delay != time.Second || cfg.Timeout != 10*time.Second || cfg.Retries != 2 || cfg.Duration != 0 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestParseLegacyFlags(t *testing.T) {
	cfg, err := Parse([]string{"-seeds", "https://example.com, https://example.org", "-max-depth", "0"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Seeds) != 2 || cfg.MaxDepth != 0 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestParseValidation(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
		want string
	}{
		{"missing URL", nil, "seed URL is required"},
		{"zero workers", []string{"--url", "https://example.com", "--workers", "0"}, "workers must be at least 1"},
		{"invalid URL", []string{"--url", "ftp://example.com"}, "invalid seed URL"},
		{"negative depth", []string{"--url", "https://example.com", "--depth", "-1"}, "depth cannot be negative"},
		{"negative duration", []string{"--url", "https://example.com", "--duration", "-1s"}, "duration cannot be negative"},
		{"negative retries", []string{"--url", "https://example.com", "--retries", "-1"}, "retries must be between"},
		{"excess retries", []string{"--url", "https://example.com", "--retries", "11"}, "retries must be between"},
		{"invalid format", []string{"--url", "https://example.com", "--format", "xml"}, "format must be"},
		{"empty output", []string{"--url", "https://example.com", "--output", ""}, "output cannot be empty"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse(tt.args, io.Discard)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want %q", err, tt.want)
			}
		})
	}
}

func TestCrawlDuration(t *testing.T) {
	cfg, err := Parse([]string{"--url", "https://example.com", "--duration", "1m30s"}, io.Discard)
	if err != nil || cfg.Duration != 90*time.Second || cfg.Timeout != 10*time.Second {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
}

func TestVersionWithoutSeeds(t *testing.T) {
	cfg, err := Parse([]string{"--version"}, io.Discard)
	if err != nil || !cfg.ShowVersion || len(cfg.Seeds) != 0 {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
	if _, err := Parse([]string{"--version=false"}, io.Discard); err == nil {
		t.Fatal("disabling version must still require crawl seeds")
	}
}

func TestOutputFormats(t *testing.T) {
	for _, format := range []string{"jsonl", "json", "csv"} {
		cfg, err := Parse([]string{"--url", "https://example.com", "--format", format}, io.Discard)
		if err != nil || cfg.Output != "output/pages."+format {
			t.Fatalf("format=%s cfg=%+v err=%v", format, cfg, err)
		}
		cfg, err = Parse([]string{"--url", "https://example.com", "--format", format, "--output", "custom.txt"}, io.Discard)
		if err != nil || cfg.Output != "custom.txt" {
			t.Fatalf("custom path lost: cfg=%+v err=%v", cfg, err)
		}
	}
}

func TestHeadersCookiesAndSitemapFlags(t *testing.T) {
	cfg, err := Parse([]string{
		"--url", "https://example.com",
		"--header", "Authorization: Bearer token123",
		"--header", "X-Custom: one",
		"--header", "X-Custom: two",
		"--cookie", "session=abc",
		"--cookie", "theme=dark",
		"--sitemap",
	}, io.Discard)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if !cfg.UseSitemap {
		t.Fatal("expected UseSitemap=true")
	}
	if got := cfg.Headers.Get("Authorization"); got != "Bearer token123" {
		t.Fatalf("Authorization header = %q", got)
	}
	if got := cfg.Headers.Values("X-Custom"); len(got) != 2 || got[0] != "one" || got[1] != "two" {
		t.Fatalf("X-Custom values = %#v", got)
	}
	if len(cfg.Cookies) != 2 || cfg.Cookies[0].Name != "session" || cfg.Cookies[0].Value != "abc" || cfg.Cookies[1].Name != "theme" {
		t.Fatalf("Cookies = %#v", cfg.Cookies)
	}

	invalidCases := [][]string{
		{"--url", "https://example.com", "--header", "MissingColon"},
		{"--url", "https://example.com", "--header", "Bad Name: val"},
		{"--url", "https://example.com", "--cookie", "missingequals"},
		{"--url", "https://example.com", "--cookie", "bad;name=val"},
		{"--url", "https://example.com", "--cookie", "name=bad;val"},
	}
	for _, args := range invalidCases {
		if _, err := Parse(args, io.Discard); err == nil {
			t.Fatalf("expected error for %v", args)
		}
	}
}

func TestScopeAndCheckpointFlags(t *testing.T) {
	for _, scope := range []string{"host", "subdomains", "any"} {
		cfg, err := Parse([]string{"--url", "https://example.com", "--scope", scope}, io.Discard)
		if err != nil || cfg.Scope != scope {
			t.Fatalf("scope=%s cfg=%+v err=%v", scope, cfg, err)
		}
	}
	if _, err := Parse([]string{"--url", "https://example.com", "--scope", "invalid"}, io.Discard); err == nil {
		t.Fatal("expected error for invalid scope")
	}
	cfg, err := Parse([]string{"--resume", "state.json", "--checkpoint", "state.json"}, io.Discard)
	if err != nil || cfg.Resume != "state.json" || cfg.Checkpoint != "state.json" {
		t.Fatalf("resume without --url failed: cfg=%+v err=%v", cfg, err)
	}
}

func TestLimitationFixFlags(t *testing.T) {
	cfg, err := Parse([]string{
		"--url", "https://example.com",
		"--max-body-bytes", "1048576",
		"--robots-policy", "allow-on-error",
		"--extract-text",
		"--render-js",
		"--render-wait", "250ms",
		"--browser-path", "/usr/bin/chromium",
	}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxBodyBytes != 1048576 || cfg.RobotsPolicy != "allow-on-error" || !cfg.ExtractText || !cfg.RenderJS || cfg.RenderWait != 250*time.Millisecond || cfg.BrowserPath != "/usr/bin/chromium" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	for _, args := range [][]string{
		{"--url", "https://example.com", "--max-body-bytes", "0"},
		{"--url", "https://example.com", "--robots-policy", "bad"},
		{"--url", "https://example.com", "--render-wait", "-1s"},
		{"--url", "https://example.com", "--log-level", "trace"},
		{"--url", "https://example.com", "--log-format", "yaml"},
		{"--url", "https://example.com", "--progress", "--progress-interval", "0s"},
		{"--url", "https://example.com", "--progress-interval", "-1s"},
	} {
		if _, err := Parse(args, io.Discard); err == nil {
			t.Fatalf("expected error for %v", args)
		}
	}
}

func TestLoggingFlags(t *testing.T) {
	cfg, err := Parse([]string{
		"--url", "https://example.com",
		"--format", "table",
		"--log-level", "debug",
		"--log-format", "json",
		"--progress",
		"--progress-interval", "5s",
	}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Format != "table" || cfg.LogLevel != "debug" || cfg.LogFormat != "json" || !cfg.Progress || cfg.ProgressInterval != 5*time.Second {
		t.Fatalf("unexpected logging/format/progress config: %+v", cfg)
	}
}
