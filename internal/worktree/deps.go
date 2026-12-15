package worktree

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// DependencyPaths returns the git-ignored paths, relative to mainRoot, that a
// worktree needs to run but that a checkout does not contain.
func DependencyPaths(mainRoot string) []string {
	var paths []string
	for _, p := range []string{"vendor", "auth.json", filepath.Join("pub", "media")} {
		if _, err := os.Stat(filepath.Join(mainRoot, p)); err == nil {
			paths = append(paths, p)
		}
	}

	// .claude holds the worktrees themselves.
	skip := map[string]bool{".git": true, ".claude": true, "vendor": true, "var": true, "generated": true, "pub": true}
	_ = filepath.WalkDir(mainRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(mainRoot, path)
		if skip[rel] {
			return filepath.SkipDir
		}
		if d.Name() == "node_modules" {
			paths = append(paths, rel)
			return filepath.SkipDir
		}
		return nil
	})
	return paths
}

// CloneTree copies src to dst, using copy-on-write clones when the filesystem
// supports them (APFS, btrfs, XFS) so large trees like vendor/ cost no space.
func CloneTree(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	var attempts [][]string
	if runtime.GOOS == "darwin" {
		attempts = [][]string{{"cp", "-cRp", src, dst}, {"cp", "-Rp", src, dst}}
	} else {
		attempts = [][]string{{"cp", "-a", "--reflink=auto", src, dst}}
	}
	var lastErr error
	for _, a := range attempts {
		out, err := exec.Command(a[0], a[1:]...).CombinedOutput()
		if err == nil {
			return nil
		}
		lastErr = fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
		_ = os.RemoveAll(dst)
	}
	return lastErr
}

// MergeClone copies everything in src that is missing in dst and returns the
// number of entries it cloned. Existing entries in dst, such as files tracked
// in git (vendor/.htaccess, pub/media placeholders), are never overwritten.
func MergeClone(src, dst string) (int, error) {
	dstInfo, err := os.Lstat(dst)
	if os.IsNotExist(err) {
		if err := CloneTree(src, dst); err != nil {
			return 0, err
		}
		return 1, nil
	}
	if err != nil {
		return 0, err
	}
	srcInfo, err := os.Lstat(src)
	if err != nil {
		return 0, err
	}
	if !srcInfo.IsDir() || !dstInfo.IsDir() {
		return 0, nil
	}

	entries, err := os.ReadDir(src)
	if err != nil {
		return 0, err
	}
	copied := 0
	for _, e := range entries {
		n, err := MergeClone(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()))
		copied += n
		if err != nil {
			return copied, err
		}
	}
	return copied, nil
}

// composerPackage is the part of a composer.lock / installed.json package
// entry that identifies the installed code.
type composerPackage struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Dist    struct {
		Reference string `json:"reference"`
	} `json:"dist"`
	Source struct {
		Reference string `json:"reference"`
	} `json:"source"`
}

func (p composerPackage) key() string {
	ref := p.Dist.Reference
	if ref == "" {
		ref = p.Source.Reference
	}
	return p.Version + "@" + ref
}

// VendorMatchesLock reports whether dir/vendor holds exactly the packages
// locked in dir/composer.lock, so composer install has nothing to do. It
// returns true when the project has no composer.lock.
func VendorMatchesLock(dir string) bool {
	lockData, err := os.ReadFile(filepath.Join(dir, "composer.lock"))
	if err != nil {
		return true
	}
	if _, err := os.Stat(filepath.Join(dir, "vendor", "autoload.php")); err != nil {
		return false
	}
	installedData, err := os.ReadFile(filepath.Join(dir, "vendor", "composer", "installed.json"))
	if err != nil {
		return false
	}

	var lock struct {
		Packages    []composerPackage `json:"packages"`
		PackagesDev []composerPackage `json:"packages-dev"`
	}
	if err := json.Unmarshal(lockData, &lock); err != nil {
		return false
	}

	// Composer 2 writes {"packages": [...], "dev": bool}, Composer 1 a plain list.
	var installed struct {
		Packages []composerPackage `json:"packages"`
		Dev      *bool             `json:"dev"`
	}
	if err := json.Unmarshal(installedData, &installed); err != nil {
		if err := json.Unmarshal(installedData, &installed.Packages); err != nil {
			return false
		}
	}

	want := make(map[string]string)
	for _, p := range lock.Packages {
		want[p.Name] = p.key()
	}
	if installed.Dev == nil || *installed.Dev {
		for _, p := range lock.PackagesDev {
			want[p.Name] = p.key()
		}
	}
	if len(want) != len(installed.Packages) {
		return false
	}
	for _, p := range installed.Packages {
		if want[p.Name] != p.key() {
			return false
		}
	}
	return true
}
