package magerunwrapper

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

const indexFileName = "index.json"

// phpMapping records which n98-magerun2 release was selected for a PHP minor
// version, and which MageBox version made that selection. A mapping made by an
// older MageBox is stale: it is still usable, but is re-resolved on next use so
// that a MageBox upgrade also brings a newer magerun2.
type phpMapping struct {
	Version    string `json:"version"`
	ResolvedBy string `json:"resolved_by"`
}

// index is the on-disk state in ~/.magebox/magerun/index.json.
type index struct {
	// PHP maps a PHP minor version ("8.5") to the selected magerun2 release.
	PHP map[string]phpMapping `json:"php"`
	// MinPHP caches the minimum PHP minor version of each release looked up.
	MinPHP map[string]string `json:"min_php"`
	// RetryAfter suppresses GitHub lookups after a failed one, so that
	// working offline does not make every magerun2 call wait for the network.
	RetryAfter time.Time `json:"retry_after,omitempty"`
}

func loadIndex(pharDir string) *index {
	idx := &index{}
	if data, err := os.ReadFile(filepath.Join(pharDir, indexFileName)); err == nil {
		_ = json.Unmarshal(data, idx) // a corrupt index is rebuilt from scratch
	}
	if idx.PHP == nil {
		idx.PHP = map[string]phpMapping{}
	}
	if idx.MinPHP == nil {
		idx.MinPHP = map[string]string{}
	}
	return idx
}

func (idx *index) save(pharDir string) error {
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(pharDir, ".index-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, filepath.Join(pharDir, indexFileName))
}

// referenced reports whether version is used by any PHP mapping.
func (idx *index) referenced(version string) bool {
	for _, m := range idx.PHP {
		if m.Version == version {
			return true
		}
	}
	return false
}
