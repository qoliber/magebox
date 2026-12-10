// Package worktree contains the logic to run git worktrees of a MageBox project
// as isolated projects: naming, git plumbing, the derived local config and
// env.php, dependency cloning, database copy helpers and setup state.
package worktree

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var namePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ValidateName checks that name can be used as a DNS label, a directory name
// and a branch name.
func ValidateName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("invalid worktree name %q: use lowercase letters, digits and hyphens (max 63 characters)", name)
	}
	return nil
}

// Root returns the directory that holds all worktrees of mainRoot:
// <mainRoot>/.claude/worktrees, the location Claude Code uses.
func Root(mainRoot string) string {
	return filepath.Join(mainRoot, ".claude", "worktrees")
}

// Dir returns the directory of worktree name for the project at mainRoot.
func Dir(mainRoot, name string) string {
	return filepath.Join(Root(mainRoot), name)
}

// FindMainRoot returns the root of the main working tree of the git repository
// containing dir, so worktree commands work from the main project and from
// inside any of its worktrees.
func FindMainRoot(dir string) (string, error) {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return "", fmt.Errorf("%s is not inside a git repository", dir)
	}
	commonDir := strings.TrimSpace(string(out))
	if filepath.Base(commonDir) != ".git" {
		return "", fmt.Errorf("unsupported repository layout (git dir %s)", commonDir)
	}
	return filepath.Dir(commonDir), nil
}

// GitWorktree is one entry of `git worktree list --porcelain`.
type GitWorktree struct {
	Path   string
	Branch string
}

// ParsePorcelain parses the output of `git worktree list --porcelain`.
func ParsePorcelain(out string) []GitWorktree {
	var list []GitWorktree
	var cur *GitWorktree
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			list = append(list, GitWorktree{Path: strings.TrimPrefix(line, "worktree ")})
			cur = &list[len(list)-1]
		case cur != nil && strings.HasPrefix(line, "branch "):
			cur.Branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		case cur != nil && line == "detached":
			cur.Branch = "(detached)"
		}
	}
	return list
}

// List returns the git worktrees of the repository at mainRoot.
func List(mainRoot string) ([]GitWorktree, error) {
	out, err := exec.Command("git", "-C", mainRoot, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return nil, fmt.Errorf("git worktree list failed: %w", err)
	}
	return ParsePorcelain(string(out)), nil
}

// Find returns the registered git worktree at path, if any.
func Find(mainRoot, path string) (*GitWorktree, error) {
	list, err := List(mainRoot)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Path == path {
			return &list[i], nil
		}
	}
	return nil, nil
}

// Head returns the commit checked out in dir, or "" when unknown.
func Head(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
