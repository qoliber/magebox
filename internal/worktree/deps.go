package worktree

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"qoliber/magebox/internal/config"
)

// MediaPath is Magento's media directory, relative to the project root.
var MediaPath = filepath.Join("pub", "media")

// skippedPaths are ignored paths a worktree must not get from the main project:
// its own configuration, what the application rebuilds, and files that would
// connect the worktree to the main project's database.
func skippedPaths(magento bool) []string {
	skip := []string{
		".git",
		".claude", // holds the worktrees themselves
		config.LocalConfigFileName,
		config.LocalConfigFileNameLegacy,
	}
	if magento {
		// env.php is derived separately.
		return append(skip, "var", "generated", filepath.Join("pub", "static"), filepath.Join("app", "etc", "env.php"))
	}
	// Laravel's bootstrap/cache can hold a cached copy of .env.
	return append(skip, ".env", "wp-config.php", filepath.Join("bootstrap", "cache"))
}

// DependencyPaths returns the git-ignored paths, relative to mainRoot, that a
// worktree needs to run but that a checkout does not contain: vendor/,
// node_modules/ and media, but also the files Magento's composer plugin puts in
// the project, such as bin/magento and pub/index.php.
func DependencyPaths(mainRoot string, magento bool) ([]string, error) {
	out, err := exec.Command("git", "-C", mainRoot, "ls-files", "-z",
		"--others", "--ignored", "--exclude-standard", "--directory").Output()
	if err != nil {
		return nil, fmt.Errorf("listing ignored files: %w", err)
	}

	skip := skippedPaths(magento)
	worktrees, err := List(mainRoot)
	if err != nil {
		return nil, err
	}
	for _, wt := range worktrees {
		if rel, err := filepath.Rel(mainRoot, wt.Path); err == nil && rel != "." && filepath.IsLocal(rel) {
			skip = append(skip, rel)
		}
	}

	seen := make(map[string]bool)
	var paths []string
	var add func(rel string)
	add = func(rel string) {
		for _, s := range skip {
			if within(rel, s) {
				return
			}
		}
		rel = dependencyRoot(rel)
		if seen[rel] {
			return
		}
		seen[rel] = true
		// A directory that contains something to skip, or media, which is
		// handled on its own, is not copied as a whole.
		split := rel != MediaPath && within(MediaPath, rel)
		for _, s := range skip {
			split = split || within(s, rel)
		}
		if split {
			if entries, err := os.ReadDir(filepath.Join(mainRoot, rel)); err == nil {
				for _, e := range entries {
					add(filepath.Join(rel, e.Name()))
				}
				return
			}
		}
		paths = append(paths, rel)
	}
	for _, entry := range strings.Split(string(out), "\x00") {
		if entry != "" {
			add(filepath.Clean(filepath.FromSlash(entry)))
		}
	}
	sort.Strings(paths)
	// Git can list a directory as well as what is in it.
	var top []string
	for _, p := range paths {
		covered := false
		for _, t := range top {
			covered = covered || within(p, t)
		}
		if !covered {
			top = append(top, p)
		}
	}
	return top, nil
}

// within reports whether path is dir or lies inside it.
func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

// dependencyRoot returns the dependency directory rel belongs to, or rel
// itself. Git lists the contents of a directory that also holds tracked files,
// such as vendor/.htaccess, one by one.
func dependencyRoot(rel string) string {
	for _, dir := range []string{"vendor", MediaPath} {
		if within(rel, dir) {
			return dir
		}
	}
	parts := strings.Split(rel, string(filepath.Separator))
	for i, part := range parts {
		if part == "node_modules" {
			return filepath.Join(parts[:i+1]...)
		}
	}
	return rel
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

// MergeLink links everything in src that is missing in dst to src, and returns
// the paths of the links relative to dst. Like MergeClone it keeps existing
// entries, such as placeholders tracked in git.
func MergeLink(src, dst string) ([]string, error) {
	dstInfo, err := os.Lstat(dst)
	if os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return nil, err
		}
		if err := os.Symlink(src, dst); err != nil {
			return nil, err
		}
		return []string{"."}, nil
	}
	if err != nil {
		return nil, err
	}
	srcInfo, err := os.Lstat(src)
	if err != nil {
		return nil, err
	}
	if !srcInfo.IsDir() || !dstInfo.IsDir() {
		return nil, nil
	}

	entries, err := os.ReadDir(src)
	if err != nil {
		return nil, err
	}
	var linked []string
	for _, e := range entries {
		sub, err := MergeLink(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()))
		for _, rel := range sub {
			linked = append(linked, filepath.Join(e.Name(), rel))
		}
		if err != nil {
			return linked, err
		}
	}
	return linked, nil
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
