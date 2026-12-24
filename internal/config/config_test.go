package config

import (
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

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
