package magerunwrapper

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"qoliber/magebox/internal/lib"
	"qoliber/magebox/internal/platform"
)

//go:embed templates/magerun2.sh
var magerun2ScriptEmbed string

func init() {
	lib.RegisterFallbackTemplate(lib.TemplateWrapper, "magerun2.sh", magerun2ScriptEmbed)
}

const WrapperName = "magerun2"

// unknownPHPKey is the index key used when the PHP version cannot be determined.
const unknownPHPKey = "unknown"

// Manager handles n98-magerun2 phar lifecycle and wrapper script installation.
type Manager struct {
	platform   *platform.Platform
	httpClient *http.Client

	// URL patterns and output, overridable in tests.
	releasesURL string
	composerURL string
	downloadURL string
	checksumURL string
	progress    io.Writer
}

// NewManager creates a new Manager.
func NewManager(p *platform.Platform) *Manager {
	return &Manager{
		platform: p,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
		releasesURL: githubReleasesURL,
		composerURL: composerJSONBase,
		downloadURL: pharDownloadBase,
		checksumURL: pharSHA256Base,
		progress:    os.Stderr,
	}
}

// ResolveOptions describes the context magerun2 is about to run in.
type ResolveOptions struct {
	// ProjectDir is the project root containing composer.lock ("" outside a project).
	ProjectDir string
	// PHPVersion is the PHP version magerun2 will run on ("8.5", "8.5.1"; "" if unknown).
	PHPVersion string
	// MageBoxVersion is the running MageBox version. Mappings made by another
	// MageBox version are re-resolved, so upgrading MageBox refreshes magerun2.
	MageBoxVersion string
}

// Resolve returns the path to the n98-magerun2 phar to use for opts.
//
// Magento < 2.4.5 always gets the legacy 7.x release. Otherwise the phar is
// chosen per PHP minor version: the first use of a PHP version (or the first
// use after a MageBox upgrade) selects the newest release whose PHP requirement
// is met and records it in index.json. Every later call is fully offline. When
// GitHub is unreachable, an already cached compatible phar is used instead.
func (m *Manager) Resolve(opts ResolveOptions) (string, error) {
	if needsLegacy(m.detectMagentoVersion(opts.ProjectDir)) {
		return m.ensurePhar(legacyVersion)
	}

	pharDir := m.pharDir()
	if err := os.MkdirAll(pharDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create magerun directory: %w", err)
	}

	php := normalizePHP(opts.PHPVersion)
	key := php
	if key == "" {
		key = unknownPHPKey
	}

	// Fast path, lock-free: the index is replaced atomically, so it can be
	// read while another process updates it.
	idx := loadIndex(pharDir)
	if path, ok := m.upToDate(idx, key, opts.MageBoxVersion); ok {
		return path, nil
	}

	// Slow path: serialize with other magerun2 invocations, then re-read the
	// index, since another process may have resolved this PHP version meanwhile.
	// Without a lock, resolving still works; only concurrent updates may race.
	if unlock, err := lockDir(pharDir); err == nil {
		defer unlock()
	}
	idx = loadIndex(pharDir)
	if path, ok := m.upToDate(idx, key, opts.MageBoxVersion); ok {
		return path, nil
	}
	current, hasCurrent := idx.PHP[key]
	if hasCurrent && !m.pharExists(current.Version) {
		hasCurrent = false
	}

	version, minPHP, err := m.selectRelease(php, idx)
	var path string
	if err == nil {
		path, err = m.ensurePhar(version)
	}
	if err != nil {
		// Offline or GitHub unavailable: keep working with what is cached.
		if hasCurrent {
			return m.pharPath(current.Version), nil
		}
		if cached := bestCachedVersion(pharDir, idx, php); cached != "" {
			return m.pharPath(cached), nil
		}
		return "", fmt.Errorf("could not determine n98-magerun2 version for PHP %s: %w", key, err)
	}

	idx.PHP[key] = phpMapping{Version: version, ResolvedBy: opts.MageBoxVersion}
	idx.MinPHP[version] = minPHP
	m.prune(pharDir, idx)
	if err := idx.save(pharDir); err != nil {
		_, _ = fmt.Fprintf(m.progress, "Warning: could not save magerun2 index: %v\n", err)
	}
	return path, nil
}

// upToDate returns the phar mapped to key when it exists and was resolved by
// the running MageBox version.
func (m *Manager) upToDate(idx *index, key, mageboxVersion string) (string, bool) {
	mapping, ok := idx.PHP[key]
	if !ok || mapping.ResolvedBy != mageboxVersion || !m.pharExists(mapping.Version) {
		return "", false
	}
	return m.pharPath(mapping.Version), true
}

// selectRelease returns the newest stable release (and its minimum PHP
// version) that runs on php. Falls back to the legacy release when no listed
// release is compatible.
func (m *Manager) selectRelease(php string, idx *index) (string, string, error) {
	releases, err := fetchReleases(m.httpClient, m.releasesURL)
	if err != nil {
		return "", "", err
	}
	for _, version := range releases {
		minPHP, known := idx.MinPHP[version]
		if !known {
			minPHP, err = fetchMinPHP(m.httpClient, m.composerURL, version)
			if err != nil {
				return "", "", err
			}
		}
		if phpSatisfies(php, minPHP) {
			return version, minPHP, nil
		}
	}
	return legacyVersion, "7.4", nil
}

// bestCachedVersion returns the newest non-legacy cached phar whose recorded
// PHP requirement is met by php, or "" if there is none.
func bestCachedVersion(pharDir string, idx *index, php string) string {
	var best string
	for _, version := range cachedVersions(pharDir) {
		if version == legacyVersion || !phpSatisfies(php, idx.MinPHP[version]) {
			continue
		}
		if best == "" || compareVersions(version, best) > 0 {
			best = version
		}
	}
	return best
}

// cachedVersions lists the versions of all phars present in pharDir.
func cachedVersions(pharDir string) []string {
	entries, err := os.ReadDir(pharDir)
	if err != nil {
		return nil
	}
	var versions []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, "n98-magerun2-") || !strings.HasSuffix(name, ".phar") {
			continue
		}
		versions = append(versions, strings.TrimSuffix(strings.TrimPrefix(name, "n98-magerun2-"), ".phar"))
	}
	return versions
}

// prune removes cached phars that no PHP mapping uses any more. The legacy
// release is kept because it is selected by Magento version, not PHP version.
func (m *Manager) prune(pharDir string, idx *index) {
	for _, version := range cachedVersions(pharDir) {
		if version == legacyVersion || idx.referenced(version) {
			continue
		}
		if err := os.Remove(filepath.Join(pharDir, pharFileName(version))); err == nil {
			delete(idx.MinPHP, version)
		}
	}
}

func pharFileName(version string) string {
	return fmt.Sprintf("n98-magerun2-%s.phar", version)
}

func (m *Manager) pharDir() string {
	return filepath.Join(m.platform.MageBoxDir(), "magerun")
}

func (m *Manager) pharPath(version string) string {
	return filepath.Join(m.pharDir(), pharFileName(version))
}

func (m *Manager) pharExists(version string) bool {
	_, err := os.Stat(m.pharPath(version))
	return err == nil
}

// detectMagentoVersion parses composer.lock in projectDir and returns the
// installed Magento package version (e.g. "2.4.8"), or "" if not found.
func (m *Manager) detectMagentoVersion(projectDir string) string {
	if projectDir == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(projectDir, "composer.lock"))
	if err != nil {
		return ""
	}

	var lock struct {
		Packages []struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return ""
	}

	for _, pkg := range lock.Packages {
		for _, name := range magentoPackageNames {
			if pkg.Name == name {
				return pkg.Version
			}
		}
	}
	return ""
}

// ensurePhar returns the path to the cached phar for version, downloading it
// from GitHub if not already present.
func (m *Manager) ensurePhar(version string) (string, error) {
	if err := os.MkdirAll(m.pharDir(), 0755); err != nil {
		return "", fmt.Errorf("failed to create magerun directory: %w", err)
	}

	dest := m.pharPath(version)
	if _, err := os.Stat(dest); err == nil {
		return dest, nil
	}

	_, _ = fmt.Fprintf(m.progress, "Downloading n98-magerun2 v%s...\n", version)
	if err := downloadFile(m.httpClient, fmt.Sprintf(m.downloadURL, version), dest); err != nil {
		return "", fmt.Errorf("failed to download n98-magerun2 v%s: %w", version, err)
	}
	if err := verifyPharChecksum(m.httpClient, m.checksumURL, dest, version); err != nil {
		_ = os.Remove(dest)
		return "", err
	}
	if err := os.Chmod(dest, 0755); err != nil {
		return "", err
	}

	return dest, nil
}

// InstalledPhar describes a cached phar and what it is selected for.
type InstalledPhar struct {
	Version string
	// UsedFor holds human-readable labels such as "PHP 8.5" or "Magento < 2.4.5".
	UsedFor []string
}

// Installed lists the cached phars with what they are selected for, newest first.
func (m *Manager) Installed() []InstalledPhar {
	pharDir := m.pharDir()
	idx := loadIndex(pharDir)

	usedFor := map[string][]string{}
	for php, mapping := range idx.PHP {
		label := "PHP " + php
		if php == unknownPHPKey {
			label = "unknown PHP"
		}
		usedFor[mapping.Version] = append(usedFor[mapping.Version], label)
	}

	versions := cachedVersions(pharDir)
	sort.Slice(versions, func(i, j int) bool { return compareVersions(versions[i], versions[j]) > 0 })

	var result []InstalledPhar
	for _, version := range versions {
		labels := usedFor[version]
		sort.Strings(labels)
		if version == legacyVersion {
			labels = append(labels, "Magento < 2.4.5")
		}
		result = append(result, InstalledPhar{Version: version, UsedFor: labels})
	}
	return result
}

// Install writes the magerun2 wrapper script to ~/.magebox/bin/magerun2.
func (m *Manager) Install() error {
	binDir := filepath.Join(m.platform.MageBoxDir(), "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return fmt.Errorf("failed to create bin directory: %w", err)
	}

	content, err := lib.GetTemplate(lib.TemplateWrapper, "magerun2.sh")
	if err != nil {
		content = magerun2ScriptEmbed
	}

	dest := filepath.Join(binDir, WrapperName)
	if err := os.WriteFile(dest, []byte(content), 0755); err != nil {
		return fmt.Errorf("failed to write magerun2 wrapper: %w", err)
	}
	return nil
}

// IsInstalled reports whether the wrapper script is installed and executable.
func (m *Manager) IsInstalled() bool {
	dest := filepath.Join(m.platform.MageBoxDir(), "bin", WrapperName)
	info, err := os.Stat(dest)
	if err != nil {
		return false
	}
	return info.Mode().Perm()&0111 != 0
}
