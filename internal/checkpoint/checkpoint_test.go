package checkpoint

import (
	"path/filepath"
	"testing"

	"github.com/DS123-ally/GoCrawl/internal/models"
)

func TestSaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "state.json")
	want := State{
		Scope:     "subdomains",
		SeedHosts: []string{"example.com"},
		Completed: []string{"https://example.com/"},
		Queue:     []models.Job{{URL: "https://example.com/a", Depth: 1}},
		NextDepth: []models.Job{{URL: "https://docs.example.com/b", Depth: 2}},
		Stats:     models.CrawlStats{Fetched: 1, Failed: 0, Duplicate: 2, PeakInFlight: 3},
	}
	if err := Save(path, want); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if got.Version != CurrentVersion || got.Scope != want.Scope || len(got.Completed) != 1 || len(got.Queue) != 1 || len(got.NextDepth) != 1 || got.Stats != want.Stats {
		t.Fatalf("loaded mismatch: got=%+v want=%+v", got, want)
	}

	// Overwrite atomically with updated state.
	want.Completed = append(want.Completed, "https://example.com/a")
	want.Queue = nil
	if err := Save(path, want); err != nil {
		t.Fatalf("second Save failed: %v", err)
	}
	got, err = Load(path)
	if err != nil || len(got.Completed) != 2 || len(got.Queue) != 0 {
		t.Fatalf("reload mismatch: got=%+v err=%v", got, err)
	}
}

func TestLoadErrors(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("expected error for missing checkpoint")
	}
}
