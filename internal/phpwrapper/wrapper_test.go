package phpwrapper

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"qoliber/magebox/internal/platform"
)

// findPHPBinary runs a wrapper's find_php_binary with version, after replacing
// the system directories it searches by directories below root.
func findPHPBinary(t *testing.T, script, root, version string) (string, error) {
	t.Helper()
	start := strings.Index(script, "find_php_binary() {")
	if start < 0 {
		t.Fatal("no find_php_binary in the wrapper")
	}
	end := strings.Index(script[start:], "\n}\n")
	fn := script[start : start+end+3]
	for _, dir := range []string{"/opt/", "/usr/"} {
		fn = strings.ReplaceAll(fn, dir, root+dir)
	}
	out, err := exec.Command("bash", "-c", fn+`find_php_binary "$1"`, "bash", version).Output()
	return strings.TrimSpace(string(out)), err
}

func TestWrappersOnlyRunInstalledPHPVersions(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	root := t.TempDir()
	installed := filepath.Join(root, "opt/homebrew/Cellar/php@8.3/8.3.1/bin/php")
	planted := filepath.Join(root, "repo/x/bin/php")
	for _, f := range []string{installed, planted} {
		if err := os.MkdirAll(filepath.Dir(f), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("#!/bin/sh\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}

	libDir := filepath.Join("..", "..", "lib", "templates", "wrappers")
	for _, path := range []string{
		"templates/php.sh", "templates/blackfire.sh",
		filepath.Join(libDir, "php.sh"), filepath.Join(libDir, "blackfire.sh"),
	} {
		t.Run(path, func(t *testing.T) {
			script, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := findPHPBinary(t, string(script), root, "8.3"); err != nil || got != installed {
				t.Errorf("8.3 = %q, %v, want %q", got, err, installed)
			}
			for _, version := range []string{"8.3/../../../../../repo", "*/../../../../../repo", "8.*", ".."} {
				if got, err := findPHPBinary(t, string(script), root, version); err == nil || got != "" {
					t.Errorf("%s = %q, want an error", version, got)
				}
			}
		})
	}
}

func TestRefreshInstalled(t *testing.T) {
	m := NewManager(&platform.Platform{HomeDir: t.TempDir()})

	// Nothing installed: refreshing must not install wrappers.
	if err := m.RefreshInstalled(); err != nil {
		t.Fatal(err)
	}
	if m.IsInstalled() || m.IsComposerInstalled() || m.IsBlackfireInstalled() {
		t.Fatal("RefreshInstalled() installed a wrapper")
	}

	if err := m.Install(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.GetWrapperPath(), []byte("#!/bin/bash\n# old\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := m.RefreshInstalled(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(m.GetWrapperPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != m.GenerateWrapper() {
		t.Error("the outdated wrapper was not replaced")
	}
	if !m.IsInstalled() {
		t.Error("the refreshed wrapper is not executable")
	}
	if m.IsBlackfireInstalled() {
		t.Error("RefreshInstalled() installed the Blackfire wrapper")
	}
}
