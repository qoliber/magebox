package main

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"qoliber/magebox/internal/cli"
	"qoliber/magebox/internal/config"
	"qoliber/magebox/internal/docker"
	"qoliber/magebox/internal/progress"
	"qoliber/magebox/internal/project"
)

var worktreeCmd = &cobra.Command{
	Use:   "worktree",
	Short: "Run git worktrees as fully isolated MageBox projects",
	Long: "Create, list and remove git worktrees that run as their own MageBox project, with their own " +
		"domains, database, search indexes and Magento configuration.\n\n" +
		"Worktrees are created in ../worktrees/<project>-<name>, relative to the main project.",
}

var worktreeCreateCmd = &cobra.Command{
	Use:   "create <name> [branch]",
	Short: "Create a worktree and set it up as an isolated project",
	Long: "Creates a git worktree in ../worktrees/<project>-<name> and turns it into a running, isolated copy of the project:\n\n" +
		"  - checks out [branch], or a branch named <name> (created from the current HEAD when it does not exist)\n" +
		"  - derives .magebox.local.yaml: project name <name>.<worktree>, hosts with .<worktree> before the TLD\n" +
		"  - clones vendor/, node_modules/, pub/media and auth.json from the main project (copy-on-write where supported)\n" +
		"  - runs composer install only when composer.lock differs from the main project\n" +
		"  - copies app/etc/env.php with its own database name, cache id_prefix, search index prefix and the\n" +
		"    base URLs of the worktree hosts (env.php takes precedence over the database)\n" +
		"  - copies the main project's database unchanged\n" +
		"  - runs setup:upgrade when needed and builds the search index, then opens the shop\n\n" +
		"Every step checks the current state first, so running the command again repairs a partially set-up worktree.",
	Args: cobra.RangeArgs(1, 2),
	RunE: runWorktreeCreate,
}

var worktreeListCmd = &cobra.Command{
	Use:   "list",
	Short: "List worktrees of the current project",
	Args:  cobra.NoArgs,
	RunE:  runWorktreeList,
}

var worktreeRemoveCmd = &cobra.Command{
	Use:   "remove <name>",
	Short: "Stop and remove a worktree, its database and search indexes",
	Long: "Stops the worktree project, drops its database, deletes its search indexes and removes the git worktree. " +
		"The branch is kept. A worktree with uncommitted changes is only removed with --force.",
	Args: cobra.ExactArgs(1),
	RunE: runWorktreeRemove,
}

var (
	worktreeNoOpen      bool
	worktreeForce       bool
	worktreeRemoveYes   bool
	worktreeNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

func init() {
	worktreeCreateCmd.Flags().BoolVar(&worktreeNoOpen, "no-open", false, "Do not open the shop in the browser")
	worktreeRemoveCmd.Flags().BoolVarP(&worktreeForce, "force", "f", false, "Remove even when the worktree has uncommitted changes")
	worktreeRemoveCmd.Flags().BoolVarP(&worktreeRemoveYes, "yes", "y", false, "Do not ask for confirmation")

	worktreeCmd.AddCommand(worktreeCreateCmd)
	worktreeCmd.AddCommand(worktreeListCmd)
	worktreeCmd.AddCommand(worktreeRemoveCmd)
	rootCmd.AddCommand(worktreeCmd)
}

// validateWorktreeName checks that name can be used as a DNS label, a directory
// name and a branch name.
func validateWorktreeName(name string) error {
	if !worktreeNamePattern.MatchString(name) {
		return fmt.Errorf("invalid worktree name %q: use lowercase letters, digits and hyphens (max 63 characters)", name)
	}
	return nil
}

// worktreeDir returns the directory of worktree name for the project at mainRoot:
// <parent of mainRoot>/worktrees/<project dir name>-<name>.
func worktreeDir(mainRoot, name string) string {
	return filepath.Join(worktreesRoot(mainRoot), filepath.Base(mainRoot)+"-"+name)
}

// worktreesRoot returns the directory that holds all worktrees of mainRoot.
func worktreesRoot(mainRoot string) string {
	return filepath.Join(filepath.Dir(mainRoot), "worktrees")
}

// findMainRoot returns the root of the main working tree of the git repository
// containing dir, so worktree commands work from the main project and from
// inside any of its worktrees.
func findMainRoot(dir string) (string, error) {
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

// gitWorktree is one entry of `git worktree list --porcelain`.
type gitWorktree struct {
	Path   string
	Branch string
}

// parseWorktreePorcelain parses the output of `git worktree list --porcelain`.
func parseWorktreePorcelain(out string) []gitWorktree {
	var list []gitWorktree
	var cur *gitWorktree
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			list = append(list, gitWorktree{Path: strings.TrimPrefix(line, "worktree ")})
			cur = &list[len(list)-1]
		case cur != nil && strings.HasPrefix(line, "branch "):
			cur.Branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		case cur != nil && line == "detached":
			cur.Branch = "(detached)"
		}
	}
	return list
}

func listGitWorktrees(mainRoot string) ([]gitWorktree, error) {
	out, err := exec.Command("git", "-C", mainRoot, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return nil, fmt.Errorf("git worktree list failed: %w", err)
	}
	return parseWorktreePorcelain(string(out)), nil
}

// hostPair maps a main project host to its worktree host.
type hostPair struct {
	Old string `json:"old"`
	New string `json:"new"`
}

// worktreeHostPairs maps every host to its worktree variant. Longer hosts come
// first so a host is never rewritten through a shorter host it contains.
func worktreeHostPairs(hosts []string, name string) []hostPair {
	seen := make(map[string]bool)
	var pairs []hostPair
	for _, h := range hosts {
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		pairs = append(pairs, hostPair{Old: h, New: suffixHostBeforeTLD(h, name)})
	}
	sort.SliceStable(pairs, func(i, j int) bool { return len(pairs[i].Old) > len(pairs[j].Old) })
	return pairs
}

// worktreeCachePrefix returns a stable cache id_prefix for a database name, so
// worktrees sharing Redis never read each other's cache entries.
func worktreeCachePrefix(dbName string) string {
	sum := sha1.Sum([]byte(dbName))
	return hex.EncodeToString(sum[:])[:3] + "_"
}

// worktreeIndexPrefix returns the search index prefix for a worktree database.
func worktreeIndexPrefix(dbName string) string {
	return strings.ToLower(dbName)
}

// sqlString quotes s as a MySQL string literal.
func sqlString(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// scopeURL is the base URL a worktree domain gets in one Magento config scope.
type scopeURL struct {
	Scope string `json:"scope"` // "default", "websites" or "stores"
	Code  string `json:"code"`
	URL   string `json:"url"`
}

// worktreeBaseURLs returns the base URL for every domain of the worktree, in
// the config scope the domain serves: its store or website when it sets a
// store_code, the default scope otherwise. Written to env.php, these take
// precedence over any base URL in the (copied) database.
func worktreeBaseURLs(cfg *config.Config) []scopeURL {
	seen := make(map[string]bool)
	var urls []scopeURL
	for _, d := range cfg.Domains {
		scope, code := "default", ""
		if d.StoreCode != "" {
			scope, code = "stores", d.StoreCode
			if d.GetStoreType() == "website" {
				scope = "websites"
			}
		}
		key := scope + "/" + code
		if seen[key] {
			continue
		}
		seen[key] = true
		scheme := "https"
		if !d.IsSSLEnabled() {
			scheme = "http"
		}
		urls = append(urls, scopeURL{Scope: scope, Code: code, URL: scheme + "://" + d.Host + "/"})
	}
	return urls
}

// envPatchScript rewrites a Magento env.php for a worktree. It reads its
// parameters from the JSON file passed as the first argument.
const envPatchScript = `<?php
$args = json_decode(file_get_contents($argv[1]), true);
$env = include $args['source'];
if (!is_array($env)) {
    fwrite(STDERR, "cannot read " . $args['source'] . "\n");
    exit(1);
}
$env['db']['connection']['default']['dbname'] = $args['dbname'];
if (isset($env['cache']['frontend']) && is_array($env['cache']['frontend'])) {
    foreach ($env['cache']['frontend'] as $key => $frontend) {
        if (is_array($frontend) && array_key_exists('id_prefix', $frontend)) {
            $env['cache']['frontend'][$key]['id_prefix'] = $args['cache_prefix'];
        }
    }
}
$search = $env['system']['default']['catalog']['search'] ?? [];
$found = false;
foreach (['opensearch_index_prefix', 'elasticsearch7_index_prefix', 'elasticsearch8_index_prefix'] as $key) {
    if (array_key_exists($key, $search)) {
        $search[$key] = $args['index_prefix'];
        $found = true;
    }
}
if (!$found) {
    $search['opensearch_index_prefix'] = $args['index_prefix'];
}
$env['system']['default']['catalog']['search'] = $search;
foreach ($args['base_urls'] as $u) {
    if ($u['scope'] === 'default') {
        $node = &$env['system']['default'];
    } else {
        $node = &$env['system'][$u['scope']][$u['code']];
    }
    foreach (['unsecure', 'secure'] as $type) {
        $node['web'][$type]['base_url'] = $u['url'];
        $node['web'][$type]['base_link_url'] = '{{' . $type . '_base_url}}';
    }
    $node['web']['cookie']['cookie_domain'] = '';
    unset($node);
}
$hosts = $args['hosts'];
array_walk_recursive($env, function (&$value) use ($hosts) {
    if (!is_string($value)) {
        return;
    }
    foreach ($hosts as $pair) {
        if ($value === $pair['old'] || $value === '.' . $pair['old']) {
            $value = str_replace($pair['old'], $pair['new'], $value);
            return;
        }
        $value = preg_replace('#//' . preg_quote($pair['old'], '#') . '(?=[/:]|$)#', '//' . $pair['new'], $value);
    }
});
if (file_put_contents($args['target'], "<?php\nreturn " . var_export($env, true) . ";\n") === false) {
    fwrite(STDERR, "cannot write " . $args['target'] . "\n");
    exit(1);
}
echo "ok";
`

// envPatch holds the parameters for envPatchScript.
type envPatch struct {
	Source      string     `json:"source"`
	Target      string     `json:"target"`
	DBName      string     `json:"dbname"`
	CachePrefix string     `json:"cache_prefix"`
	IndexPrefix string     `json:"index_prefix"`
	Hosts       []hostPair `json:"hosts"`
	BaseURLs    []scopeURL `json:"base_urls"`
}

// runPHPScript runs a PHP script with a JSON argument file and returns its output.
func runPHPScript(phpBin, script string, arg any) (string, error) {
	dir, err := os.MkdirTemp("", "magebox-worktree-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)

	scriptPath := filepath.Join(dir, "script.php")
	argPath := filepath.Join(dir, "args.json")
	data, err := json.Marshal(arg)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(scriptPath, []byte(script), 0600); err != nil {
		return "", err
	}
	if err := os.WriteFile(argPath, data, 0600); err != nil {
		return "", err
	}

	out, err := exec.Command(phpBin, scriptPath, argPath).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// envDBNameScript prints the default connection's database name from env.php.
const envDBNameScript = `<?php
$args = json_decode(file_get_contents($argv[1]), true);
$env = include $args['source'];
echo is_array($env) ? ($env['db']['connection']['default']['dbname'] ?? '') : '';
`

// envDatabaseName reads the database name from a Magento env.php.
func envDatabaseName(phpBin, envPath string) string {
	out, err := runPHPScript(phpBin, envDBNameScript, map[string]string{"source": envPath})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// worktreeDependencyPaths returns the git-ignored paths, relative to mainRoot,
// that a worktree needs to run but that a checkout does not contain.
func worktreeDependencyPaths(mainRoot string) []string {
	var paths []string
	for _, p := range []string{"vendor", "auth.json", filepath.Join("pub", "media")} {
		if _, err := os.Stat(filepath.Join(mainRoot, p)); err == nil {
			paths = append(paths, p)
		}
	}

	skip := map[string]bool{".git": true, "vendor": true, "var": true, "generated": true, "pub": true}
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

// cloneTree copies src to dst, using copy-on-write clones when the filesystem
// supports them (APFS, btrfs, XFS) so large trees like vendor/ cost no space.
func cloneTree(src, dst string) error {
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

// worktreeSetup holds everything needed to bring a worktree up.
type worktreeSetup struct {
	Name     string
	MainRoot string
	Path     string
	MainCfg  *config.Config
}

func runWorktreeCreate(cmd *cobra.Command, args []string) error {
	name := args[0]
	if err := validateWorktreeName(name); err != nil {
		cli.PrintError("%v", err)
		return nil
	}

	cwd, err := getCwd()
	if err != nil {
		return err
	}
	mainRoot, err := findMainRoot(cwd)
	if err != nil {
		cli.PrintError("%v", err)
		return nil
	}
	mainCfg, ok := loadProjectConfig(mainRoot)
	if !ok {
		return nil
	}

	branch := ""
	if len(args) == 2 {
		branch = args[1]
	}

	s := &worktreeSetup{Name: name, MainRoot: mainRoot, Path: worktreeDir(mainRoot, name), MainCfg: mainCfg}

	cli.PrintTitle("Creating worktree %s", name)
	fmt.Println()

	if err := s.ensureGitWorktree(branch); err != nil {
		cli.PrintError("%v", err)
		return nil
	}
	return s.bringUp(!worktreeNoOpen)
}

// bringUp runs every setup step after the git worktree exists. Each step checks
// the current state first, so it also repairs a partially set-up worktree.
func (s *worktreeSetup) bringUp(open bool) error {
	if err := s.ensureLocalConfig(); err != nil {
		cli.PrintError("%v", err)
		return nil
	}
	s.ensureGitExclude()

	wtCfg, ok := loadProjectConfig(s.Path)
	if !ok {
		return nil
	}

	p, err := getPlatform()
	if err != nil {
		return err
	}
	phpBin := p.PHPBinary(s.MainCfg.PHP)

	s.ensureDependencies()
	s.ensureComposer()

	pairs := s.hostPairs(wtCfg)
	envReady := s.ensureEnvPHP(phpBin, wtCfg, pairs)

	mgr := project.NewManager(p)
	if err := startProject(mgr, s.Path, false); err != nil {
		return err
	}
	cli.PrintSuccess("Project %s started", cli.Highlight(wtCfg.Name))

	if !envReady {
		// No env.php to start from: MageBox generated one on start, give it the
		// worktree's search index prefix too.
		s.ensureEnvPHP(phpBin, wtCfg, pairs)
	}

	markerDir := filepath.Join(p.MageBoxDir(), "worktrees")
	dbOK, err := s.ensureDatabaseCopy(phpBin, wtCfg, markerDir)
	if err != nil {
		cli.PrintError("%v", err)
		cli.PrintInfo("Fix the cause and run the command again; the incomplete copy is removed first")
		return fmt.Errorf("worktree %s is not ready", s.Name)
	}

	if dbOK && wtCfg.IsMagento() {
		s.ensureSchemaUpToDate(phpBin)
		s.ensureConfigImported(phpBin)
		s.ensureSearchIndex(phpBin, wtCfg)
	}

	fmt.Println()
	cli.PrintSuccess("Worktree %s is ready: %s", cli.Highlight(s.Name), cli.Path(s.Path))
	if !open {
		return nil
	}
	return openProject(s.Path)
}

// ensureGitWorktree creates the git worktree unless it already exists.
func (s *worktreeSetup) ensureGitWorktree(branch string) error {
	worktrees, err := listGitWorktrees(s.MainRoot)
	if err != nil {
		return err
	}
	for _, wt := range worktrees {
		if wt.Path == s.Path {
			cli.PrintInfo("Git worktree exists: %s (%s)", cli.Path(s.Path), wt.Branch)
			return nil
		}
	}
	if _, err := os.Stat(s.Path); err == nil {
		return fmt.Errorf("%s exists but is not a git worktree of %s", s.Path, s.MainRoot)
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0755); err != nil {
		return err
	}

	var gitArgs []string
	switch {
	case branch != "":
		gitArgs = []string{"worktree", "add", s.Path, branch}
	case exec.Command("git", "-C", s.MainRoot, "show-ref", "--verify", "--quiet", "refs/heads/"+s.Name).Run() == nil:
		branch = s.Name
		gitArgs = []string{"worktree", "add", s.Path, s.Name}
	default:
		branch = s.Name
		gitArgs = []string{"worktree", "add", "-b", s.Name, s.Path}
	}

	gitCmd := exec.Command("git", append([]string{"-C", s.MainRoot}, gitArgs...)...)
	if out, err := gitCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git worktree add failed: %s", strings.TrimSpace(string(out)))
	}
	cli.PrintSuccess("Git worktree created: %s (%s)", cli.Path(s.Path), branch)
	return nil
}

// ensureLocalConfig (re)writes the worktree's .magebox.local.yaml.
func (s *worktreeSetup) ensureLocalConfig() error {
	src, err := os.ReadFile(filepath.Join(s.Path, config.ConfigFileName))
	if os.IsNotExist(err) {
		src, err = os.ReadFile(filepath.Join(s.Path, config.ConfigFileNameLegacy))
	}
	if err != nil {
		return fmt.Errorf("cannot read %s in worktree: %w", config.ConfigFileName, err)
	}
	out, err := worktreeLocalConfig(src, s.Name)
	if err != nil {
		return err
	}
	dest := filepath.Join(s.Path, config.LocalConfigFileName)
	if err := os.WriteFile(dest, out, 0644); err != nil {
		return fmt.Errorf("cannot write %s: %w", config.LocalConfigFileName, err)
	}
	cli.PrintSuccess("Wrote %s", config.LocalConfigFileName)
	return nil
}

// ensureGitExclude keeps the generated .magebox.local.yaml out of git status,
// so the worktree stays clean and can be removed without --force.
func (s *worktreeSetup) ensureGitExclude() {
	if exec.Command("git", "-C", s.Path, "check-ignore", "-q", config.LocalConfigFileName).Run() == nil {
		return
	}
	excludePath := filepath.Join(s.MainRoot, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(excludePath), 0755); err != nil {
		return
	}
	f, err := os.OpenFile(excludePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "\n# MageBox worktree overrides\n/%s\n", config.LocalConfigFileName)
}

// ensureDependencies clones git-ignored dependencies from the main project.
func (s *worktreeSetup) ensureDependencies() {
	for _, rel := range worktreeDependencyPaths(s.MainRoot) {
		start := time.Now()
		copied, err := mergeClone(filepath.Join(s.MainRoot, rel), filepath.Join(s.Path, rel))
		if err != nil {
			cli.PrintWarning("Could not copy %s: %v", rel, err)
			continue
		}
		if copied > 0 {
			cli.PrintSuccess("Copied %s (%s)", rel, time.Since(start).Round(time.Millisecond))
		}
	}
}

// mergeClone copies everything in src that is missing in dst and returns the
// number of entries it cloned. Existing entries in dst, such as files tracked
// in git (vendor/.htaccess, pub/media placeholders), are never overwritten.
func mergeClone(src, dst string) (int, error) {
	dstInfo, err := os.Lstat(dst)
	if os.IsNotExist(err) {
		if err := cloneTree(src, dst); err != nil {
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
		n, err := mergeClone(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()))
		copied += n
		if err != nil {
			return copied, err
		}
	}
	return copied, nil
}

// ensureComposer runs composer install when the worktree's composer.lock
// differs from the main project's (whose vendor/ was cloned).
func (s *worktreeSetup) ensureComposer() {
	wtLock, err := os.ReadFile(filepath.Join(s.Path, "composer.lock"))
	if err != nil {
		return
	}
	mainLock, _ := os.ReadFile(filepath.Join(s.MainRoot, "composer.lock"))
	_, vendorErr := os.Stat(filepath.Join(s.Path, "vendor", "autoload.php"))
	if bytes.Equal(wtLock, mainLock) && vendorErr == nil {
		return
	}

	composerBin, err := exec.LookPath("composer")
	if err != nil {
		cli.PrintWarning("composer.lock differs from the main project, but composer is not in PATH: run composer install in %s", s.Path)
		return
	}
	cli.PrintInfo("composer.lock differs from the main project, running composer install...")
	c := exec.Command(composerBin, "install", "--no-interaction")
	c.Dir = s.Path
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	if err := c.Run(); err != nil {
		cli.PrintWarning("composer install failed: %v", err)
	}
}

// hostPairs maps the hosts of the main project, and those in the worktree's own
// .magebox.yaml (its branch may differ), to the worktree hosts.
func (s *worktreeSetup) hostPairs(wtCfg *config.Config) []hostPair {
	var hosts []string
	for _, d := range s.MainCfg.Domains {
		hosts = append(hosts, d.Host)
	}
	if src, err := os.ReadFile(filepath.Join(s.Path, config.ConfigFileName)); err == nil {
		var branchCfg struct {
			Domains []struct {
				Host string `yaml:"host"`
			} `yaml:"domains"`
		}
		if yaml.Unmarshal(src, &branchCfg) == nil {
			for _, d := range branchCfg.Domains {
				hosts = append(hosts, d.Host)
			}
		}
	}

	// Never rewrite a host that already is a worktree host.
	wtHosts := make(map[string]bool)
	for _, d := range wtCfg.Domains {
		wtHosts[d.Host] = true
	}
	var pairs []hostPair
	for _, p := range worktreeHostPairs(hosts, s.Name) {
		if !wtHosts[p.Old] {
			pairs = append(pairs, p)
		}
	}
	return pairs
}

// ensureEnvPHP derives the worktree's env.php from the main project's, so it
// keeps the crypt key and locked config values; like .magebox.local.yaml it is
// rewritten on every run. Without a main env.php the worktree's own is patched.
// It returns false when there was no env.php to start from.
func (s *worktreeSetup) ensureEnvPHP(phpBin string, wtCfg *config.Config, pairs []hostPair) bool {
	target := filepath.Join(s.Path, "app", "etc", "env.php")
	source := filepath.Join(s.MainRoot, "app", "etc", "env.php")
	if _, err := os.Stat(source); err != nil {
		source = target
		if _, err := os.Stat(source); err != nil {
			return false
		}
	}

	dbName := wtCfg.DatabaseName()
	_, err := runPHPScript(phpBin, envPatchScript, envPatch{
		Source:      source,
		Target:      target,
		DBName:      dbName,
		CachePrefix: worktreeCachePrefix(dbName),
		IndexPrefix: worktreeIndexPrefix(dbName),
		Hosts:       pairs,
		BaseURLs:    worktreeBaseURLs(wtCfg),
	})
	if err != nil {
		cli.PrintWarning("Could not write app/etc/env.php: %v", err)
		return false
	}
	cli.PrintSuccess("Wrote app/etc/env.php (database %s, index prefix %s, base URLs for %d domains)",
		dbName, worktreeIndexPrefix(dbName), len(wtCfg.Domains))
	return true
}

// mysqlExec runs SQL in the project's database container and returns stdout.
func mysqlExec(db *dbInfo, database, sql string) (string, error) {
	args := []string{"exec", db.ContainerName, db.clientBin(), "-uroot", "-p" + docker.DefaultDBRootPassword, "-N", "-B"}
	if database != "" {
		args = append(args, database)
	}
	args = append(args, "-e", sql)
	var stderr bytes.Buffer
	c := exec.Command("docker", args...)
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		return "", fmt.Errorf("%v: %s", err, filterPasswordWarning(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// filterPasswordWarning drops the client's "password on the command line" warning.
func filterPasswordWarning(s string) string {
	var keep []string
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		if strings.Contains(line, "Using a password on the command line") || line == "" {
			continue
		}
		keep = append(keep, line)
	}
	return strings.Join(keep, "\n")
}

// ensureDatabaseCopy copies the main project's database into the worktree's
// database when that one has no tables yet. The copy is not modified: every
// worktree-specific setting lives in env.php, which takes precedence.
//
// A marker file in markerDir exists while a copy is in progress. If it is still
// there on the next run, the copy failed or was interrupted: the incomplete
// database is dropped and copied again. It returns false, without an error,
// when the project has no database to copy.
func (s *worktreeSetup) ensureDatabaseCopy(phpBin string, wtCfg *config.Config, markerDir string) (bool, error) {
	db, err := getDbInfo(wtCfg)
	if err != nil {
		return false, nil
	}
	target := wtCfg.DatabaseName()

	source := envDatabaseName(phpBin, filepath.Join(s.MainRoot, "app", "etc", "env.php"))
	if source == "" {
		source = s.MainCfg.DatabaseName()
	}
	if source == target {
		return false, fmt.Errorf("worktree database %s is the main project's database, refusing to copy", target)
	}

	marker := filepath.Join(markerDir, target+".copying")
	if _, err := os.Stat(marker); err == nil {
		cli.PrintWarning("The previous copy into %s did not finish, dropping it", target)
		if _, err := mysqlExec(db, "", fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", target)); err != nil {
			return false, fmt.Errorf("dropping incomplete database %s: %w", target, err)
		}
	}

	count, err := mysqlExec(db, "", fmt.Sprintf(
		"SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = %s", sqlString(target)))
	if err != nil {
		return false, fmt.Errorf("inspecting database %s: %w", target, err)
	}
	if count != "0" {
		_ = os.Remove(marker)
		cli.PrintInfo("Database %s already has data, not copying", target)
		return true, nil
	}

	if err := os.MkdirAll(markerDir, 0755); err != nil {
		return false, err
	}
	if err := os.WriteFile(marker, []byte(source+"\n"), 0644); err != nil {
		return false, err
	}
	if err := copyDatabase(db, source, target); err != nil {
		if _, dropErr := mysqlExec(db, "", fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", target)); dropErr == nil {
			_ = os.Remove(marker)
		}
		return false, fmt.Errorf("copying database %s to %s failed: %w", source, target, err)
	}
	_ = os.Remove(marker)
	return true, nil
}

// tailBuffer keeps the last bytes written to it.
type tailBuffer struct {
	buf []byte
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-t.max:]...)
	}
	return len(p), nil
}

// dumpCompleted reports whether a mysqldump stream ended normally: mysqldump
// writes "-- Dump completed" as its last line.
func dumpCompleted(tail []byte) bool {
	return bytes.Contains(tail, []byte("-- Dump completed"))
}

// copyDatabase streams a dump of source into target inside the database container.
func copyDatabase(db *dbInfo, source, target string) error {
	if _, err := mysqlExec(db, "", fmt.Sprintf(
		"CREATE DATABASE IF NOT EXISTS `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci", target)); err != nil {
		return err
	}

	cli.PrintInfo("Copying database %s to %s...", source, target)
	pw := "-p" + docker.DefaultDBRootPassword
	dump := exec.Command("docker", "exec", db.ContainerName, db.dumpBin(), "-uroot", pw,
		"--single-transaction", "--quick", "--no-tablespaces", "--routines", "--triggers",
		// Skip tables that cannot be dumped (e.g. orphaned in the data dictionary)
		// instead of aborting the whole copy; they are reported below.
		"--force", source)
	restore := exec.Command("docker", "exec", "-i", db.ContainerName, db.clientBin(), "-uroot", pw, target)

	var dumpErr, restoreErr bytes.Buffer
	dump.Stderr = &dumpErr
	restore.Stderr = &restoreErr

	stdout, err := dump.StdoutPipe()
	if err != nil {
		return err
	}
	bar := progress.NewBar("Copying")
	tail := &tailBuffer{max: 512}
	restore.Stdin = progress.NewReader(io.TeeReader(bufio.NewReaderSize(stdout, 1<<20), tail), 0, bar.Update)

	if err := dump.Start(); err != nil {
		return err
	}
	start := time.Now()
	runErr := restore.Run()
	if runErr != nil {
		_ = dump.Process.Kill()
		_, _ = io.Copy(io.Discard, stdout)
	}
	waitErr := dump.Wait()
	bar.Finish()

	if runErr != nil {
		return fmt.Errorf("import: %v %s", runErr, filterPasswordWarning(restoreErr.String()))
	}
	if waitErr != nil {
		if !dumpCompleted(tail.buf) {
			return fmt.Errorf("dump: %v %s", waitErr, filterPasswordWarning(dumpErr.String()))
		}
		// --force: the dump finished, but some tables could not be dumped.
		for _, line := range strings.Split(filterPasswordWarning(dumpErr.String()), "\n") {
			if line != "" {
				cli.PrintWarning("Skipped: %s", line)
			}
		}
	}
	cli.PrintSuccess("Database copied in %s", time.Since(start).Round(time.Second))
	return nil
}

// runMagento runs bin/magento in the worktree, streaming its output.
func (s *worktreeSetup) runMagento(phpBin string, args ...string) error {
	c := exec.Command(phpBin, append([]string{"bin/magento"}, args...)...)
	c.Dir = s.Path
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	return c.Run()
}

// ensureSchemaUpToDate runs setup:upgrade when the worktree's code expects a
// different database schema than the copied database has.
func (s *worktreeSetup) ensureSchemaUpToDate(phpBin string) {
	c := exec.Command(phpBin, "bin/magento", "setup:db:status")
	c.Dir = s.Path
	if c.Run() == nil {
		return
	}
	cli.PrintInfo("Database schema needs an upgrade, running setup:upgrade...")
	if err := s.runMagento(phpBin, "setup:upgrade", "--keep-generated"); err != nil {
		cli.PrintWarning("setup:upgrade failed: %v", err)
	}
}

// ensureConfigImported runs app:config:import when the configuration in
// env.php (rewritten for the worktree) differs from what Magento has imported.
func (s *worktreeSetup) ensureConfigImported(phpBin string) {
	c := exec.Command(phpBin, "bin/magento", "app:config:status")
	c.Dir = s.Path
	if c.Run() == nil {
		return
	}
	cli.PrintInfo("Importing the worktree configuration (app:config:import)...")
	if err := s.runMagento(phpBin, "app:config:import", "--no-interaction"); err != nil {
		cli.PrintWarning("app:config:import failed: %v", err)
	}
}

// searchPort returns the host port of the project's search engine, or 0.
func searchPort(cfg *config.Config) int {
	switch {
	case cfg.Services.HasOpenSearch():
		return docker.GetOpenSearchPort()
	case cfg.Services.HasElasticsearch():
		return docker.StandardElasticsearchPort
	}
	return 0
}

// searchIndexes returns the names of the indexes starting with prefix.
func searchIndexes(port int, prefix string) ([]string, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/_cat/indices/%s_*?h=index", port, prefix))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("search engine returned %s", resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(body)), nil
}

// ensureSearchIndex builds the worktree's catalog search index when it has none.
func (s *worktreeSetup) ensureSearchIndex(phpBin string, wtCfg *config.Config) {
	port := searchPort(wtCfg)
	if port == 0 {
		return
	}
	prefix := worktreeIndexPrefix(wtCfg.DatabaseName())
	if indexes, err := searchIndexes(port, prefix); err == nil && len(indexes) > 0 {
		return
	}
	cli.PrintInfo("Building search index %s_*...", prefix)
	if err := s.runMagento(phpBin, "indexer:reindex", "catalogsearch_fulltext"); err != nil {
		cli.PrintWarning("Reindex failed: %v", err)
	}
}

func runWorktreeList(cmd *cobra.Command, args []string) error {
	cwd, err := getCwd()
	if err != nil {
		return err
	}
	mainRoot, err := findMainRoot(cwd)
	if err != nil {
		cli.PrintError("%v", err)
		return nil
	}
	worktrees, err := listGitWorktrees(mainRoot)
	if err != nil {
		cli.PrintError("%v", err)
		return nil
	}

	prefix := filepath.Join(worktreesRoot(mainRoot), filepath.Base(mainRoot)+"-")
	found := false
	for _, wt := range worktrees {
		if !strings.HasPrefix(wt.Path, prefix) {
			continue
		}
		if !found {
			cli.PrintTitle("Worktrees of %s", filepath.Base(mainRoot))
			fmt.Println()
			found = true
		}
		name := strings.TrimPrefix(wt.Path, prefix)
		url := ""
		if cfg, err := config.LoadFromPath(wt.Path); err == nil && len(cfg.Domains) > 0 {
			scheme := "https"
			if !cfg.Domains[0].IsSSLEnabled() {
				scheme = "http"
			}
			url = scheme + "://" + cfg.Domains[0].Host
		}
		fmt.Printf("  %-20s %-30s %s\n", cli.Highlight(name), wt.Branch, cli.URL(url))
		fmt.Printf("  %-20s %s\n", "", cli.Path(wt.Path))
	}
	if !found {
		cli.PrintInfo("No worktrees. Create one with %s", cli.Command("magebox worktree create <name>"))
	}
	return nil
}

func runWorktreeRemove(cmd *cobra.Command, args []string) error {
	name := args[0]
	if err := validateWorktreeName(name); err != nil {
		cli.PrintError("%v", err)
		return nil
	}
	cwd, err := getCwd()
	if err != nil {
		return err
	}
	mainRoot, err := findMainRoot(cwd)
	if err != nil {
		cli.PrintError("%v", err)
		return nil
	}
	path := worktreeDir(mainRoot, name)

	worktrees, err := listGitWorktrees(mainRoot)
	if err != nil {
		cli.PrintError("%v", err)
		return nil
	}
	registered := false
	for _, wt := range worktrees {
		if wt.Path == path {
			registered = true
		}
	}
	if !registered {
		cli.PrintError("No worktree %s at %s", name, path)
		return nil
	}

	if !worktreeForce {
		out, err := exec.Command("git", "-C", path, "status", "--porcelain").Output()
		if err == nil && len(bytes.TrimSpace(out)) > 0 {
			cli.PrintError("Worktree %s has uncommitted changes; commit them or use --force", name)
			return nil
		}
	}

	wtCfg, cfgErr := config.LoadFromPath(path)
	dbName := ""
	if cfgErr == nil {
		dbName = wtCfg.DatabaseName()
	}

	if !worktreeRemoveYes {
		fmt.Printf("This removes %s", cli.Path(path))
		if dbName != "" {
			fmt.Printf(", database %s and its search indexes", cli.Highlight(dbName))
		}
		fmt.Print(". Continue? [y/N]: ")
		var confirm string
		_, _ = fmt.Scanln(&confirm)
		if confirm != "y" && confirm != "Y" {
			cli.PrintInfo("Aborted")
			return nil
		}
	}

	if cfgErr == nil {
		p, err := getPlatform()
		if err != nil {
			return err
		}
		if err := project.NewManager(p).Stop(path); err != nil {
			cli.PrintWarning("Stopping project: %v", err)
		} else {
			cli.PrintSuccess("Project %s stopped", wtCfg.Name)
		}

		if db, err := getDbInfo(wtCfg); err == nil {
			mainCfg, mainErr := config.LoadFromPath(mainRoot)
			if mainErr == nil && mainCfg.DatabaseName() == dbName {
				cli.PrintError("Database %s belongs to the main project, not dropping it", dbName)
			} else if _, err := mysqlExec(db, "", fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", dbName)); err != nil {
				cli.PrintWarning("Dropping database %s: %v", dbName, err)
			} else {
				cli.PrintSuccess("Database %s dropped", dbName)
			}
		}

		if port := searchPort(wtCfg); port != 0 {
			removeSearchIndexes(port, worktreeIndexPrefix(dbName))
		}
	}

	gitArgs := []string{"-C", mainRoot, "worktree", "remove", path}
	if worktreeForce {
		gitArgs = append(gitArgs, "--force")
	}
	if out, err := exec.Command("git", gitArgs...).CombinedOutput(); err != nil {
		cli.PrintError("git worktree remove failed: %s", strings.TrimSpace(string(out)))
		return nil
	}
	cli.PrintSuccess("Worktree %s removed (branch kept)", name)
	return nil
}

// removeSearchIndexes deletes every index starting with prefix.
func removeSearchIndexes(port int, prefix string) {
	indexes, err := searchIndexes(port, prefix)
	if err != nil {
		cli.PrintWarning("Listing search indexes: %v", err)
		return
	}
	client := &http.Client{Timeout: 30 * time.Second}
	removed := 0
	for _, idx := range indexes {
		req, err := http.NewRequest(http.MethodDelete, fmt.Sprintf("http://127.0.0.1:%d/%s", port, idx), nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			removed++
		}
	}
	if removed > 0 {
		cli.PrintSuccess("Removed %d search indexes (%s_*)", removed, prefix)
	}
}
