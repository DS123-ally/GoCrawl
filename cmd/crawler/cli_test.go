package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCLIEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the crawler executable")
	}
	binary := filepath.Join(t.TempDir(), "crawler.exe")
	buildCtx, stopBuild := context.WithTimeout(context.Background(), time.Minute)
	defer stopBuild()
	flags := "-X main.version=v0.0.0-test -X main.commit=testcommit -X main.buildDate=2026-01-01T00:00:00Z"
	if output, err := exec.CommandContext(buildCtx, "go", "build", "-ldflags", flags, "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	t.Run("version", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "existing.jsonl")
		const original = "existing output\n"
		if err := os.WriteFile(path, []byte(original), 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "--version", "--output", path)
		cmd.Dir = dir
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("version: %v context=%v stderr=%s", err, ctx.Err(), stderr.String())
		}
		want := fmt.Sprintf("GoCrawl v0.0.0-test (commit testcommit, built 2026-01-01T00:00:00Z, %s/%s, %s)\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
		if stdout.String() != want || stderr.Len() != 0 {
			t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != original {
			t.Fatalf("version changed output: %q err=%v", data, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "output")); !os.IsNotExist(err) {
			t.Fatalf("version created an output directory: %v", err)
		}
	})
	var blockedHits atomic.Int32
	var filteredHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprint(w, "User-agent: *\nDisallow: /private\n")
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<title>Home, "你好"</title><a href="/ok">ok</a><a href="/ok#duplicate">duplicate</a><a href="/private">blocked</a><a href="/missing">missing</a><a href="/redirect">redirect</a><a href="/">home</a>`)
		case "/ok":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<title>OK</title>")
		case "/redirect":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/private":
			blockedHits.Add(1)
		case "/slow":
			<-r.Context().Done()
		case "/retry-wait":
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/docs":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<a href="/docs/guide">guide</a><a href="/ok">extra include</a><a href="/downloads">downloads</a><a href="/docs/private">private</a><a href="/docs/image.png">image</a><a href="/docs/redirect">excluded redirect</a><a href="/docs/allowed-redirect">allowed redirect</a>`)
		case "/docs/guide":
			fmt.Fprint(w, "guide")
		case "/docs/redirect":
			http.Redirect(w, r, "/docs/private", http.StatusFound)
		case "/docs/allowed-redirect":
			http.Redirect(w, r, "/docs/guide", http.StatusFound)
		case "/downloads", "/docs/private", "/docs/image.png":
			filteredHits.Add(1)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	for _, format := range []string{"jsonl", "json", "csv"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			args := []string{"--workers", "3",
				"--delay", "0", "--retries", "0", "--depth", "2", "--format", format}
			if format == "json" {
				seedFile := filepath.Join(dir, "seeds.txt")
				if err := os.WriteFile(seedFile, []byte("\uFEFF# Local seeds\r\n"+server.URL+"\r\n\r\n"+server.URL+"/#duplicate\r\n"), 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--seed-file", "seeds.txt")
			} else {
				args = append(args, "--url", server.URL, "--url", server.URL+"/#duplicate")
			}
			// Exercise the explicit path as well as format-dependent default paths.
			path := "output/pages." + format
			if format == "csv" {
				path = filepath.Join("custom", "results.csv")
				args = append(args, "--output", path)
			}
			cmd := exec.CommandContext(ctx, binary, args...)
			cmd.Dir = dir
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("run: %v\n%s", err, stderr.String())
			}
			terminal := make(map[string]page)
			decoder := json.NewDecoder(&stdout)
			for {
				var result page
				err := decoder.Decode(&result)
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatalf("terminal output: %v", err)
				}
				if _, exists := terminal[result.URL]; exists {
					t.Fatalf("duplicate output for %s", result.URL)
				}
				if result.Status > 0 && (result.Attempts != 1 || result.FetchTimeMS < 0) {
					t.Fatalf("missing request metrics: %+v", result)
				}
				if result.Error == "blocked by robots.txt" && (result.Attempts != 0 || result.FetchTimeMS != 0) {
					t.Fatalf("blocked page has HTTP metrics: %+v", result)
				}
				terminal[result.URL] = result
			}
			if len(terminal) != 5 || terminal[server.URL+"/"].Title != "Home, \"你好\"" ||
				terminal[server.URL+"/private"].Error != "blocked by robots.txt" || terminal[server.URL+"/missing"].Status != 404 {
				t.Fatalf("unexpected results: %+v", terminal)
			}
			const prefix = "Crawl statistics: fetched=3 failed=2 duplicates=4 robots_blocked=1 peak_in_flight="
			_, after, found := strings.Cut(stderr.String(), prefix)
			var peak int
			if !found {
				t.Fatalf("missing summary: %s", stderr.String())
			}
			if _, err := fmt.Sscanf(after, "%d", &peak); err != nil || peak < 1 || peak > 3 ||
				!strings.Contains(stderr.String(), "Visited 5 URLs; results saved to "+path) {
				t.Fatalf("invalid summary: %s", stderr.String())
			}
			data, err := os.ReadFile(filepath.Join(dir, path))
			if err != nil {
				t.Fatal(err)
			}
			switch format {
			case "jsonl":
				// File and terminal must contain the same streamed records.
				for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
					var result page
					if err := json.Unmarshal(line, &result); err != nil || !reflect.DeepEqual(result, terminal[result.URL]) {
						t.Fatalf("file record=%s err=%v", line, err)
					}
					delete(terminal, result.URL)
				}
			case "json":
				var results []page
				if err := json.Unmarshal(data, &results); err != nil || len(results) != len(terminal) {
					t.Fatalf("JSON output: %s err=%v", data, err)
				}
				for _, result := range results {
					if !reflect.DeepEqual(result, terminal[result.URL]) {
						t.Fatalf("file and terminal differ for %s", result.URL)
					}
					delete(terminal, result.URL)
				}
			case "csv":
				rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
				if err != nil || len(rows) != len(terminal)+1 || len(rows[0]) != 10 || rows[0][0] != "url" {
					t.Fatalf("CSV rows=%v err=%v", rows, err)
				}
				for _, row := range rows[1:] {
					result, exists := terminal[row[0]]
					if !exists || row[3] != result.Title || row[6] != result.Error {
						t.Fatalf("CSV row does not match terminal: %v", row)
					}
					attempts, attemptErr := strconv.Atoi(row[8])
					fetchTime, timeErr := strconv.ParseFloat(row[9], 64)
					if attemptErr != nil || timeErr != nil || attempts != result.Attempts || fetchTime != result.FetchTimeMS {
						t.Fatalf("CSV metrics differ from terminal: %v", row)
					}
					delete(terminal, row[0])
				}
			}
			if len(terminal) != 0 {
				t.Fatalf("file is missing results: %+v", terminal)
			}
		})
	}
	if blockedHits.Load() != 0 {
		t.Fatal("requested a robots-blocked page")
	}

	t.Run("URL filters", func(t *testing.T) {
		dir := t.TempDir()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "--url", server.URL+"/docs", "--url", server.URL+"/downloads",
			"--include", "^/docs(/|$)", "--include", "^/ok$", "--exclude", "^/docs/private", "--exclude", `\.png$`,
			"--max-pages", "5", "--delay", "0", "--retries", "0", "--format", "json", "--quiet")
		cmd.Dir = dir
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("filtered crawl: %v\n%s", err, stderr.String())
		}
		data, err := os.ReadFile(filepath.Join(dir, "output", "pages.json"))
		if err != nil {
			t.Fatal(err)
		}
		var results []page
		if err := json.Unmarshal(data, &results); err != nil {
			t.Fatal(err)
		}
		want := map[string]bool{"/docs": true, "/ok": true, "/docs/guide": true, "/docs/redirect": true, "/docs/allowed-redirect": true}
		for _, result := range results {
			path := strings.TrimPrefix(result.URL, server.URL)
			if !want[path] {
				t.Fatalf("unexpected or duplicate filtered result: %+v", result)
			}
			delete(want, path)
			if path == "/docs/redirect" && result.Error != "redirect excluded by URL filters" {
				t.Fatalf("missing redirect filter error: %+v", result)
			}
		}
		if len(want) != 0 || filteredHits.Load() != 0 || stdout.Len() != 0 ||
			!strings.Contains(stderr.String(), "fetched=4 failed=1") || !strings.Contains(stderr.String(), "Visited 5 URLs") {
			t.Fatalf("missing=%v filtered hits=%d stdout=%s stderr=%s", want, filteredHits.Load(), stdout.String(), stderr.String())
		}
	})

	t.Run("all seeds filtered", func(t *testing.T) {
		dir := t.TempDir()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "--url", server.URL+"/downloads", "--include", "^/docs(/|$)", "--format", "json")
		cmd.Dir = dir
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("empty crawl: %v\n%s", err, output)
		}
		data, err := os.ReadFile(filepath.Join(dir, "output", "pages.json"))
		if err != nil || strings.TrimSpace(string(data)) != "[]" || filteredHits.Load() != 0 ||
			!strings.Contains(string(output), "Visited 0 URLs") || !strings.Contains(string(output), "peak_in_flight=0") {
			t.Fatalf("file=%s err=%v output=%s", data, err, output)
		}
	})

	for _, format := range []string{"jsonl", "json", "csv"} {
		t.Run("quiet "+format, func(t *testing.T) {
			dir := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "--url", server.URL+"/ok", "--quiet",
				"--retries", "0", "--format", format)
			cmd.Dir = dir
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("quiet exit: %v\n%s", err, stderr.String())
			}
			if stdout.Len() != 0 || !strings.Contains(stderr.String(), "fetched=1 failed=0") ||
				!strings.Contains(stderr.String(), "Visited 1 URLs; results saved") {
				t.Fatalf("stdout=%s stderr=%s", stdout.String(), stderr.String())
			}
			data, err := os.ReadFile(filepath.Join(dir, "output", "pages."+format))
			if err != nil {
				t.Fatal(err)
			}
			switch format {
			case "jsonl":
				var result page
				if err := json.Unmarshal(data, &result); err != nil || result.Title != "OK" {
					t.Fatalf("JSON Lines=%s err=%v", data, err)
				}
			case "json":
				var results []page
				if err := json.Unmarshal(data, &results); err != nil || len(results) != 1 || results[0].Title != "OK" {
					t.Fatalf("JSON=%s err=%v", data, err)
				}
			case "csv":
				rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
				if err != nil || len(rows) != 2 || len(rows[1]) != 10 || rows[1][3] != "OK" {
					t.Fatalf("CSV=%s err=%v", data, err)
				}
			}
		})
	}

	for _, path := range []string{"/slow", "/retry-wait"} {
		t.Run("duration "+path, func(t *testing.T) {
			dir := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "--url", server.URL+"/ok", "--url", server.URL+path,
				"--workers", "1", "--delay", "0", "--duration", "1s", "--timeout", "10s", "--retries", "2", "--format", "json")
			cmd.Dir = dir
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("duration exit: %v\n%s", err, stderr.String())
			}
			if !strings.Contains(stderr.String(), "Crawl time limit reached.") ||
				!strings.Contains(stderr.String(), "fetched=1 failed=1") ||
				!strings.Contains(stderr.String(), "Visited 2 URLs; results saved") {
				t.Fatalf("missing duration summary: %s", stderr.String())
			}
			data, err := os.ReadFile(filepath.Join(dir, "output", "pages.json"))
			if err != nil {
				t.Fatal(err)
			}
			var results []page
			if err := json.Unmarshal(data, &results); err != nil || len(results) != 2 {
				t.Fatalf("invalid finalized JSON: %s err=%v", data, err)
			}
			if results[0].URL != server.URL+"/ok" || results[0].Title != "OK" ||
				results[1].URL != server.URL+path || !strings.Contains(results[1].Error, "context deadline exceeded") {
				t.Fatalf("unexpected duration results: %+v", results)
			}
			decoder := json.NewDecoder(&stdout)
			for _, expected := range results {
				var actual page
				if err := decoder.Decode(&actual); err != nil || !reflect.DeepEqual(actual, expected) {
					t.Fatalf("terminal mismatch: actual=%+v expected=%+v err=%v", actual, expected, err)
				}
			}
		})
	}

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"format", []string{"--format", "xml"}},
		{"workers", []string{"--workers", "0"}},
		{"URL", []string{"--url", "ftp://example.com"}},
		{"duration", []string{"--duration", "-1s"}},
		{"seed file", []string{"--seed-file", filepath.Join(t.TempDir(), "missing.txt")}},
		{"include pattern", []string{"--include", "["}},
		{"exclude pattern", []string{"--exclude", ""}},
	} {
		t.Run("invalid "+tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "existing.jsonl")
			const original = "existing crawl results\n"
			if err := os.WriteFile(path, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			args := append([]string{"--url", server.URL, "--output", path}, tc.args...)
			cmd := exec.CommandContext(ctx, binary, args...)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			err := cmd.Run()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 2 || stderr.Len() == 0 {
				t.Fatalf("expected validation exit code 2: err=%v stderr=%s", err, stderr.String())
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != original {
				t.Fatalf("validation changed existing output: data=%q err=%v", data, err)
			}
		})
	}
}
