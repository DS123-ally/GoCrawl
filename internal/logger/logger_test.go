package logger

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestNewTextAndLevels(t *testing.T) {
	var buf bytes.Buffer
	log, err := New(&buf, "warn", "text")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	log.Info("ignored info", "url", "https://example.com")
	if buf.Len() != 0 {
		t.Fatalf("expected info to be filtered at warn level, got %q", buf.String())
	}
	log.Warn("rate limited", "url", "https://example.com", "status", 429)
	out := buf.String()
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, `msg="rate limited"`) || !strings.Contains(out, "status=429") {
		t.Fatalf("unexpected text output: %q", out)
	}
}

func TestNewJSON(t *testing.T) {
	var buf bytes.Buffer
	log, err := New(&buf, "debug", "json")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	log.Debug("fetched", "url", "https://example.com", "depth", 1)
	var record map[string]any
	if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
		t.Fatalf("invalid json log: %v (%s)", err, buf.String())
	}
	if record["level"] != "DEBUG" || record["msg"] != "fetched" || record["url"] != "https://example.com" {
		t.Fatalf("unexpected json record: %v", record)
	}
}

func TestNewInvalidOptions(t *testing.T) {
	if _, err := New(nil, "trace", "text"); err == nil {
		t.Fatal("expected error for invalid log level")
	}
	if _, err := New(nil, "info", "xml"); err == nil {
		t.Fatal("expected error for invalid log format")
	}
}
