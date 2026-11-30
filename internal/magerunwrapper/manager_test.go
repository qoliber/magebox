package magerunwrapper

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"qoliber/magebox/internal/platform"
)

// fakeGitHub serves a release list, per-tag composer.json files and phars.
type fakeGitHub struct {
	server   *httptest.Server
	releases []string          // newest first
	phpReq   map[string]string // tag → require.php
	requests atomic.Int32
	offline  atomic.Bool
	delay    time.Duration
	missing  map[string]bool // tags whose composer.json returns 404
	paths    sync.Map        // path → *atomic.Int32
}

func newFakeGitHub(t *testing.T, releases []string, phpReq map[string]string) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{releases: releases, phpReq: phpReq}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		time.Sleep(f.delay)
		c, _ := f.paths.LoadOrStore(r.URL.Path, new(atomic.Int32))
		c.(*atomic.Int32).Add(1)
		if f.offline.Load() {
			http.Error(w, "offline", http.StatusServiceUnavailable)
			return
		}
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		switch {
		case len(parts) == 1 && parts[0] == "releases":
			var out []map[string]any
			for _, tag := range f.releases {
				out = append(out, map[string]any{"tag_name": tag})
			}
			out = append(out, map[string]any{"tag_name": "99.0.0-rc1", "prerelease": true})
			_ = json.NewEncoder(w).Encode(out)
		case len(parts) == 2 && parts[1] == "composer.json" && f.missing[parts[0]]:
			http.NotFound(w, r)
		case len(parts) == 2 && parts[1] == "composer.json":
			_ = json.NewEncoder(w).Encode(map[string]any{"require": map[string]string{"php": f.phpReq[parts[0]]}})
		case len(parts) == 2 && parts[1] == "phar":
			_, _ = io.WriteString(w, "phar "+parts[0])
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeGitHub) count(path string) int32 {
	if c, ok := f.paths.Load(path); ok {
		return c.(*atomic.Int32).Load()
	}
	return 0
}

func newTestManager(t *testing.T, gh *fakeGitHub) (*Manager, string) {
	t.Helper()
	home := t.TempDir()
	m := NewManager(&platform.Platform{HomeDir: home})
	m.releasesURL = gh.server.URL + "/releases"
	m.composerURL = gh.server.URL + "/%s/composer.json"
	m.downloadURL = gh.server.URL + "/%s/phar"
	m.checksumURL = gh.server.URL + "/%s/sha256" // 404 → verification skipped
	m.progress = io.Discard
	return m, filepath.Join(home, ".magebox", "magerun")
}

func defaultGitHub(t *testing.T) *fakeGitHub {
	return newFakeGitHub(t,
		[]string{"10.1.0", "10.0.0", "9.5.1", "9.4.0"},
		map[string]string{"10.1.0": "^8.2", "10.0.0": "^8.2", "9.5.1": "^8.0", "9.4.0": "^8.0"},
	)
}

func writeComposerLock(t *testing.T, dir, magentoVersion string) {
	t.Helper()
	lock := fmt.Sprintf(`{"packages":[{"name":"magento/product-community-edition","version":%q}]}`, magentoVersion)
	if err := os.WriteFile(filepath.Join(dir, "composer.lock"), []byte(lock), 0644); err != nil {
		t.Fatal(err)
	}
}

func writePhar(t *testing.T, pharDir, version string) {
	t.Helper()
	if err := os.MkdirAll(pharDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pharDir, pharFileName(version)), []byte("old"), 0755); err != nil {
		t.Fatal(err)
	}
}

func resolveVersion(t *testing.T, m *Manager, opts ResolveOptions) string {
	t.Helper()
	path, err := m.Resolve(opts)
	if err != nil {
		t.Fatalf("Resolve(%+v) error: %v", opts, err)
	}
	return strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "n98-magerun2-"), ".phar")
}

func TestResolveSelectsNewestCompatibleReleasePerPHP(t *testing.T) {
	tests := []struct {
		php  string
		want string
	}{
		{"8.5", "10.1.0"},
		{"8.2.10", "10.1.0"},
		{"8.1", "9.5.1"},
		{"", "10.1.0"}, // unknown PHP → newest
	}
	for _, tt := range tests {
		t.Run("php "+tt.php, func(t *testing.T) {
			m, _ := newTestManager(t, defaultGitHub(t))
			got := resolveVersion(t, m, ResolveOptions{PHPVersion: tt.php, MageBoxVersion: "2.3.0"})
			if got != tt.want {
				t.Errorf("got %s, want %s", got, tt.want)
			}
		})
	}
}

func TestResolveIsOfflineOnceMapped(t *testing.T) {
	gh := defaultGitHub(t)
	m, _ := newTestManager(t, gh)
	opts := ResolveOptions{PHPVersion: "8.5", MageBoxVersion: "2.3.0"}

	resolveVersion(t, m, opts)
	before := gh.requests.Load()
	if got := resolveVersion(t, m, opts); got != "10.1.0" {
		t.Fatalf("got %s, want 10.1.0", got)
	}
	if after := gh.requests.Load(); after != before {
		t.Errorf("second Resolve made %d network requests, want 0", after-before)
	}
}

func TestResolveKeepsPharPerPHPVersion(t *testing.T) {
	gh := defaultGitHub(t)
	m, pharDir := newTestManager(t, gh)

	if got := resolveVersion(t, m, ResolveOptions{PHPVersion: "8.1", MageBoxVersion: "2.3.0"}); got != "9.5.1" {
		t.Fatalf("PHP 8.1: got %s, want 9.5.1", got)
	}
	if got := resolveVersion(t, m, ResolveOptions{PHPVersion: "8.5", MageBoxVersion: "2.3.0"}); got != "10.1.0" {
		t.Fatalf("PHP 8.5: got %s, want 10.1.0", got)
	}

	// Switching back to 8.1 must not hit the network nor have lost the phar.
	before := gh.requests.Load()
	if got := resolveVersion(t, m, ResolveOptions{PHPVersion: "8.1", MageBoxVersion: "2.3.0"}); got != "9.5.1" {
		t.Fatalf("PHP 8.1 again: got %s, want 9.5.1", got)
	}
	if gh.requests.Load() != before {
		t.Error("switching back to PHP 8.1 made network requests")
	}
	for _, v := range []string{"9.5.1", "10.1.0"} {
		if _, err := os.Stat(filepath.Join(pharDir, pharFileName(v))); err != nil {
			t.Errorf("phar %s missing: %v", v, err)
		}
	}
}

func TestResolveRefreshesAfterMageBoxUpgrade(t *testing.T) {
	gh := defaultGitHub(t)
	gh.releases = []string{"9.4.0"}
	m, pharDir := newTestManager(t, gh)

	if got := resolveVersion(t, m, ResolveOptions{PHPVersion: "8.5", MageBoxVersion: "2.2.0"}); got != "9.4.0" {
		t.Fatalf("got %s, want 9.4.0", got)
	}

	// New magerun2 releases appear; same MageBox version keeps the mapping.
	gh.releases = []string{"10.1.0", "9.5.1", "9.4.0"}
	if got := resolveVersion(t, m, ResolveOptions{PHPVersion: "8.5", MageBoxVersion: "2.2.0"}); got != "9.4.0" {
		t.Fatalf("same MageBox version: got %s, want 9.4.0", got)
	}

	// After a MageBox upgrade the mapping is re-resolved and the old phar pruned.
	if got := resolveVersion(t, m, ResolveOptions{PHPVersion: "8.5", MageBoxVersion: "2.3.0"}); got != "10.1.0" {
		t.Fatalf("after upgrade: got %s, want 10.1.0", got)
	}
	if _, err := os.Stat(filepath.Join(pharDir, pharFileName("9.4.0"))); !os.IsNotExist(err) {
		t.Errorf("unused 9.4.0 phar should have been pruned, stat err = %v", err)
	}
}

func TestResolveMigratesUnindexedCache(t *testing.T) {
	// Pre-index MageBox left a 9.4.0 phar behind without index.json.
	m, pharDir := newTestManager(t, defaultGitHub(t))
	writePhar(t, pharDir, "9.4.0")
	writePhar(t, pharDir, legacyVersion)

	if got := resolveVersion(t, m, ResolveOptions{PHPVersion: "8.5", MageBoxVersion: "2.3.0"}); got != "10.1.0" {
		t.Fatalf("got %s, want 10.1.0", got)
	}
	if _, err := os.Stat(filepath.Join(pharDir, pharFileName("9.4.0"))); !os.IsNotExist(err) {
		t.Errorf("stale 9.4.0 phar should have been pruned, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(pharDir, pharFileName(legacyVersion))); err != nil {
		t.Errorf("legacy phar must be kept: %v", err)
	}
}

func TestResolveOfflineFallbacks(t *testing.T) {
	t.Run("stale mapping is used", func(t *testing.T) {
		gh := defaultGitHub(t)
		m, _ := newTestManager(t, gh)
		resolveVersion(t, m, ResolveOptions{PHPVersion: "8.1", MageBoxVersion: "2.2.0"})

		gh.offline.Store(true)
		if got := resolveVersion(t, m, ResolveOptions{PHPVersion: "8.1", MageBoxVersion: "2.3.0"}); got != "9.5.1" {
			t.Errorf("got %s, want 9.5.1", got)
		}
	})

	t.Run("compatible cached phar is used for a new PHP version", func(t *testing.T) {
		gh := defaultGitHub(t)
		m, _ := newTestManager(t, gh)
		resolveVersion(t, m, ResolveOptions{PHPVersion: "8.5", MageBoxVersion: "2.3.0"}) // 10.1.0, min 8.2
		resolveVersion(t, m, ResolveOptions{PHPVersion: "8.1", MageBoxVersion: "2.3.0"}) // 9.5.1, min 8.0

		gh.offline.Store(true)
		if got := resolveVersion(t, m, ResolveOptions{PHPVersion: "8.0", MageBoxVersion: "2.3.0"}); got != "9.5.1" {
			t.Errorf("PHP 8.0: got %s, want 9.5.1 (10.1.0 needs 8.2)", got)
		}
		if got := resolveVersion(t, m, ResolveOptions{PHPVersion: "8.4", MageBoxVersion: "2.3.0"}); got != "10.1.0" {
			t.Errorf("PHP 8.4: got %s, want 10.1.0", got)
		}
	})

	t.Run("nothing cached is an error", func(t *testing.T) {
		gh := defaultGitHub(t)
		gh.offline.Store(true)
		m, _ := newTestManager(t, gh)
		if _, err := m.Resolve(ResolveOptions{PHPVersion: "8.5", MageBoxVersion: "2.3.0"}); err == nil {
			t.Error("expected an error when offline with an empty cache")
		}
	})
}

func TestResolveLegacyMagento(t *testing.T) {
	gh := defaultGitHub(t)
	m, _ := newTestManager(t, gh)
	project := t.TempDir()
	writeComposerLock(t, project, "2.4.4-p3")

	got := resolveVersion(t, m, ResolveOptions{ProjectDir: project, PHPVersion: "8.1", MageBoxVersion: "2.3.0"})
	if got != legacyVersion {
		t.Errorf("got %s, want %s", got, legacyVersion)
	}
}

func TestInstalled(t *testing.T) {
	m, pharDir := newTestManager(t, defaultGitHub(t))
	writePhar(t, pharDir, legacyVersion)
	resolveVersion(t, m, ResolveOptions{PHPVersion: "8.5", MageBoxVersion: "2.3.0"})
	resolveVersion(t, m, ResolveOptions{PHPVersion: "8.4", MageBoxVersion: "2.3.0"})
	resolveVersion(t, m, ResolveOptions{PHPVersion: "8.1", MageBoxVersion: "2.3.0"})

	got := m.Installed()
	want := []InstalledPhar{
		{Version: "10.1.0", UsedFor: []string{"PHP 8.4", "PHP 8.5"}},
		{Version: "9.5.1", UsedFor: []string{"PHP 8.1"}},
		{Version: legacyVersion, UsedFor: []string{"Magento < 2.4.5"}},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("Installed() = %v, want %v", got, want)
	}
}

func TestResolveConcurrentFirstRuns(t *testing.T) {
	gh := defaultGitHub(t)
	gh.delay = 20 * time.Millisecond // widen the window between reading and saving the index
	m, pharDir := newTestManager(t, gh)

	phpVersions := []string{"8.1", "8.2", "8.4", "8.5", "8.0", "8.3"}
	var wg sync.WaitGroup
	errs := make(chan error, len(phpVersions))
	for _, php := range phpVersions {
		wg.Add(1)
		go func(php string) {
			defer wg.Done()
			// A separate Manager per goroutine mimics separate magerun2 processes.
			pm := *m
			path, err := pm.Resolve(ResolveOptions{PHPVersion: php, MageBoxVersion: "2.3.0"})
			if err != nil {
				errs <- fmt.Errorf("PHP %s: %w", php, err)
				return
			}
			if _, err := os.Stat(path); err != nil {
				errs <- fmt.Errorf("PHP %s: resolved phar missing: %w", php, err)
			}
		}(php)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	idx := loadIndex(pharDir)
	for _, php := range phpVersions {
		mapping, ok := idx.PHP[php]
		if !ok {
			t.Errorf("mapping for PHP %s lost", php)
			continue
		}
		if _, err := os.Stat(filepath.Join(pharDir, pharFileName(mapping.Version))); err != nil {
			t.Errorf("phar %s for PHP %s missing: %v", mapping.Version, php, err)
		}
	}
}

func TestResolveNoCompatibleReleaseIsAnError(t *testing.T) {
	// Only the legacy release supports PHP 7.4, but it must not be used for
	// Magento >= 2.4.5 (or an unknown Magento version).
	m, _ := newTestManager(t, defaultGitHub(t))
	if path, err := m.Resolve(ResolveOptions{PHPVersion: "7.4", MageBoxVersion: "2.3.0"}); err == nil {
		t.Errorf("expected an error, got %s", path)
	}
}

func TestResolveSkipsReleaseWithoutComposerJSON(t *testing.T) {
	gh := defaultGitHub(t)
	gh.missing = map[string]bool{"10.1.0": true}
	m, _ := newTestManager(t, gh)
	if got := resolveVersion(t, m, ResolveOptions{PHPVersion: "8.5", MageBoxVersion: "2.3.0"}); got != "10.0.0" {
		t.Errorf("got %s, want 10.0.0", got)
	}
}

func TestResolveCachesRejectedReleaseRequirements(t *testing.T) {
	gh := defaultGitHub(t)
	m, _ := newTestManager(t, gh)
	resolveVersion(t, m, ResolveOptions{PHPVersion: "8.1", MageBoxVersion: "2.2.0"}) // rejects 10.1.0 and 10.0.0

	resolveVersion(t, m, ResolveOptions{PHPVersion: "8.1", MageBoxVersion: "2.3.0"})
	for _, tag := range []string{"10.1.0", "10.0.0", "9.5.1"} {
		if n := gh.count("/" + tag + "/composer.json"); n != 1 {
			t.Errorf("composer.json for %s fetched %d times, want 1", tag, n)
		}
	}
}

func TestResolveBacksOffWhileOffline(t *testing.T) {
	gh := defaultGitHub(t)
	m, _ := newTestManager(t, gh)
	resolveVersion(t, m, ResolveOptions{PHPVersion: "8.5", MageBoxVersion: "2.2.0"})

	// MageBox was upgraded, but GitHub is unreachable.
	gh.offline.Store(true)
	resolveVersion(t, m, ResolveOptions{PHPVersion: "8.5", MageBoxVersion: "2.3.0"})
	before := gh.requests.Load()
	if got := resolveVersion(t, m, ResolveOptions{PHPVersion: "8.5", MageBoxVersion: "2.3.0"}); got != "10.1.0" {
		t.Fatalf("got %s, want 10.1.0", got)
	}
	if after := gh.requests.Load(); after != before {
		t.Errorf("made %d network requests during backoff, want 0", after-before)
	}
}

func TestResolveOfflinePrefersKnownCompatiblePhar(t *testing.T) {
	gh := defaultGitHub(t)
	m, pharDir := newTestManager(t, gh)
	resolveVersion(t, m, ResolveOptions{PHPVersion: "8.1", MageBoxVersion: "2.3.0"}) // 9.5.1, min 8.0 known
	writePhar(t, pharDir, "10.1.0")                                                  // left by old MageBox, requirement unknown

	gh.offline.Store(true)
	if got := resolveVersion(t, m, ResolveOptions{PHPVersion: "8.0", MageBoxVersion: "2.3.0"}); got != "9.5.1" {
		t.Errorf("got %s, want 9.5.1", got)
	}
}
