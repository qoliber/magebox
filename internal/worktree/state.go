package worktree

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
)

// State is what MageBox remembers about a worktree between runs, stored
// outside the worktree in ~/.magebox/worktrees/<database>.json.
type State struct {
	// Strip is the strip specification the database was copied with, reused
	// when an interrupted copy is redone.
	Strip string `json:"strip,omitempty"`
	// MediaCopied is set once pub/media has been cloned from, or linked to, the
	// main project.
	MediaCopied bool `json:"media_copied,omitempty"`
	// Fingerprint identifies the code and configuration the Magento checks
	// (setup:upgrade, app:config:import) last passed for.
	Fingerprint string `json:"fingerprint,omitempty"`
}

// StatePath returns the state file of the worktree database dbName.
func StatePath(stateDir, dbName string) string {
	return filepath.Join(stateDir, dbName+".json")
}

// LoadState reads a state file; a missing or unreadable file is an empty state.
func LoadState(path string) *State {
	s := &State{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, s)
	}
	return s
}

// Save writes the state file.
func (s *State) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

// Fingerprint hashes what decides whether the worktree's database schema and
// imported configuration are current: the checked-out commit, the locked
// packages and Magento's config.php and env.php.
func Fingerprint(dir string) string {
	h := sha1.New()
	h.Write([]byte(Head(dir)))
	for _, rel := range []string{"composer.lock", "app/etc/config.php", "app/etc/env.php"} {
		h.Write([]byte{0})
		if data, err := os.ReadFile(filepath.Join(dir, rel)); err == nil {
			h.Write(data)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
