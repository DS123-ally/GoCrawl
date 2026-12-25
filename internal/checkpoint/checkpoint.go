// Package checkpoint persists and restores crawl frontier state on disk.
package checkpoint

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/DS123-ally/GoCrawl/internal/models"
)

const CurrentVersion = 1

// State captures the resumable state of a crawl.
type State struct {
	Version   int               `json:"version"`
	Scope     string            `json:"scope,omitempty"`
	SeedHosts []string          `json:"seed_hosts,omitempty"`
	Completed []string          `json:"completed,omitempty"`
	Queue     []models.Job      `json:"queue,omitempty"`
	NextDepth []models.Job      `json:"next_depth,omitempty"`
	Stats     models.CrawlStats `json:"stats"`
}

// Save atomically writes a checkpoint state as JSON.
func Save(path string, state State) error {
	state.Version = CurrentVersion
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".gocrawl-checkpoint-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// Load reads and validates a checkpoint JSON file.
func Load(path string) (State, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return State{}, err
	}
	var state State
	if err := json.Unmarshal(data, &state); err != nil {
		return State{}, fmt.Errorf("decode checkpoint %q: %w", path, err)
	}
	if state.Version != CurrentVersion {
		return State{}, fmt.Errorf("unsupported checkpoint version %d", state.Version)
	}
	return state, nil
}
