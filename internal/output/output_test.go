package output

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DS123-ally/GoCrawl/internal/models"
)

func TestOutputRoundTrip(t *testing.T) {
	results := []models.Result{
		{URL: "https://example.com/?q=1", Status: 200, Title: "Hello, \"world\"\n你好", Links: []string{"https://example.com/a", "https://example.com/b"}, FetchedAt: time.Date(2026, 12, 24, 10, 0, 0, 123, time.UTC), Attempts: 2, FetchTimeMS: 12.5},
		{URL: "https://example.com/blocked", Depth: 1, Error: "blocked by robots.txt"},
	}
	for _, format := range []string{"jsonl", "json", "csv"} {
		t.Run(format, func(t *testing.T) {
			var file, terminal bytes.Buffer
			enc, err := New(&file, &terminal, format)
			if err != nil {
				t.Fatal(err)
			}
			for _, result := range results {
				if err := enc.Encode(result); err != nil {
					t.Fatal(err)
				}
			}
			if err := enc.Close(); err != nil {
				t.Fatal(err)
			}
			saved := file.String()
			if err := enc.Close(); err != nil || file.String() != saved {
				t.Fatal("Close must be idempotent")
			}
			var terminalResults []models.Result
			decoder := json.NewDecoder(&terminal)
			for range results {
				var result models.Result
				if err := decoder.Decode(&result); err != nil {
					t.Fatal(err)
				}
				terminalResults = append(terminalResults, result)
			}
			if !reflect.DeepEqual(terminalResults, results) {
				t.Fatalf("terminal results=%+v", terminalResults)
			}
			switch format {
			case "json":
				var decoded []models.Result
				if err := json.Unmarshal(file.Bytes(), &decoded); err != nil || !reflect.DeepEqual(decoded, results) {
					t.Fatalf("JSON=%s err=%v", file.String(), err)
				}
			case "jsonl":
				var expected bytes.Buffer
				for _, result := range results {
					json.NewEncoder(&expected).Encode(result)
				}
				if file.String() != expected.String() {
					t.Fatal("JSON Lines changed")
				}
			case "csv":
				rows, err := csv.NewReader(&file).ReadAll()
				if err != nil || len(rows) != 3 || len(rows[0]) != 10 {
					t.Fatalf("rows=%v err=%v", rows, err)
				}
				if rows[1][3] != results[0].Title || rows[2][6] != results[1].Error || rows[2][7] != "" {
					t.Fatalf("CSV fields lost: %v", rows)
				}
				if rows[0][8] != "attempts" || rows[0][9] != "fetch_time_ms" || rows[1][8] != "2" || rows[1][9] != "12.5" || rows[2][8] != "0" || rows[2][9] != "0" {
					t.Fatalf("CSV request metrics lost: %v", rows)
				}
				var links []string
				if err := json.Unmarshal([]byte(rows[1][4]), &links); err != nil || !reflect.DeepEqual(links, results[0].Links) {
					t.Fatal("CSV links lost")
				}
			}
		})
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestEmptyAndFailedOutput(t *testing.T) {
	for _, format := range []string{"jsonl", "json", "csv"} {
		var file bytes.Buffer
		enc, err := New(&file, nil, format)
		if err != nil {
			t.Fatal(err)
		}
		if err := enc.Close(); err != nil {
			t.Fatal(err)
		}
		if format == "json" && strings.TrimSpace(file.String()) != "[]" {
			t.Fatalf("invalid empty JSON: %s", file.String())
		}
		enc, err = New(failingWriter{}, nil, format)
		if err == nil {
			err = enc.Encode(models.Result{URL: "https://example.com"})
		}
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("format=%s lost write error: %v", format, err)
		}
	}
}
