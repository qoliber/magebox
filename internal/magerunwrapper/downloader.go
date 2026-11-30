package magerunwrapper

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	githubReleasesURL = "https://api.github.com/repos/netz98/n98-magerun2/releases?per_page=30"
	composerJSONBase  = "https://raw.githubusercontent.com/netz98/n98-magerun2/%s/composer.json"
	pharDownloadBase  = "https://github.com/netz98/n98-magerun2/releases/download/%s/n98-magerun2.phar"
	pharSHA256Base    = "https://github.com/netz98/n98-magerun2/releases/download/%s/n98-magerun2.phar.sha256"
)

type githubRelease struct {
	TagName    string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

// fetchReleases returns the stable release versions published on GitHub,
// newest first.
func fetchReleases(client *http.Client, url string) ([]string, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github.v3+json")
	req.Header.Set("User-Agent", "MageBox")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GitHub API request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API returned status %d", resp.StatusCode)
	}

	var releases []githubRelease
	if err := json.NewDecoder(resp.Body).Decode(&releases); err != nil {
		return nil, fmt.Errorf("failed to parse GitHub response: %w", err)
	}

	var versions []string
	for _, r := range releases {
		if r.Draft || r.Prerelease || r.TagName == "" {
			continue
		}
		versions = append(versions, strings.TrimPrefix(r.TagName, "v"))
	}
	sort.SliceStable(versions, func(i, j int) bool {
		return compareVersions(versions[i], versions[j]) > 0
	})
	return versions, nil
}

// errNoComposerJSON means a release has no readable composer.json, so its PHP
// requirement is unknown and the release is skipped.
var errNoComposerJSON = errors.New("release has no composer.json")

// fetchMinPHP returns the minimum PHP minor version required by the release
// tagged version, read from its composer.json ("" when it cannot be determined).
func fetchMinPHP(client *http.Client, urlPattern, version string) (string, error) {
	resp, err := client.Get(fmt.Sprintf(urlPattern, version))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return "", errNoComposerJSON
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("composer.json for v%s returned HTTP %d", version, resp.StatusCode)
	}

	var composer struct {
		Require map[string]string `json:"require"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&composer); err != nil {
		return "", fmt.Errorf("failed to parse composer.json for v%s: %w", version, err)
	}
	return parseMinPHP(composer.Require["php"]), nil
}

// verifyPharChecksum downloads the published SHA256 checksum and verifies the
// phar at pharPath. Returns nil if the checksum file is unavailable (graceful
// degradation) or if the hash matches.
func verifyPharChecksum(client *http.Client, urlPattern, pharPath, version string) error {
	url := fmt.Sprintf(urlPattern, version)
	resp, err := client.Get(url)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			resp.Body.Close()
		}
		return nil // checksum file not published — skip verification
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil
	}

	// Format is "hexhash  filename" (shasum standard)
	fields := strings.Fields(string(body))
	if len(fields) == 0 {
		return nil
	}
	expected := strings.ToLower(fields[0])

	data, err := os.ReadFile(pharPath)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])

	if actual != expected {
		return fmt.Errorf("SHA256 mismatch for n98-magerun2 v%s: expected %s, got %s", version, expected, actual)
	}
	return nil
}

func downloadFile(client *http.Client, url, dest string) error {
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download returned HTTP %d", resp.StatusCode)
	}

	tmp, err := os.CreateTemp(filepath.Dir(dest), ".n98-magerun2-*.phar")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	if _, err := io.Copy(tmp, resp.Body); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	return os.Rename(tmpName, dest)
}
