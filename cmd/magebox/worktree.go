package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"qoliber/magebox/internal/cli"
	"qoliber/magebox/internal/config"
	"qoliber/magebox/internal/database"
	"qoliber/magebox/internal/docker"
	"qoliber/magebox/internal/progress"
	"qoliber/magebox/internal/project"
	"qoliber/magebox/internal/worktree"
)

var worktreeCmd = &cobra.Command{
	Use:   "worktree",
	Short: "Run git worktrees as fully isolated MageBox projects",
	Long: "Create, list and remove git worktrees that run as their own MageBox project, with their own " +
		"domains, database, search indexes and Magento configuration.\n\n" +
		"Worktrees are created in .claude/worktrees/<name> inside the main project.",
}

var worktreeCreateCmd = &cobra.Command{
	Use:   "create <name> [branch]",
	Short: "Create a worktree and set it up as an isolated project",
	Long: "Creates a git worktree in .claude/worktrees/<name> and turns it into a running, isolated copy of the project:\n\n" +
		"  - checks out [branch], or a branch named <name> (created from the current HEAD when it does not exist)\n" +
		"  - derives .magebox.local.yaml: project name <name>.<worktree>, hosts with .<worktree> before the TLD,\n" +
		"    database <database>_<worktree>\n" +
		"  - clones the git-ignored files from the main project, such as vendor/, node_modules/, pub/media and\n" +
		"    bin/magento (copy-on-write where supported; --link-media links pub/media instead)\n" +
		"  - runs composer install when vendor/ does not match the worktree's composer.lock\n" +
		"  - copies app/etc/env.php with its own database name, cache id_prefix, search index prefix and the\n" +
		"    base URLs of the worktree hosts (env.php takes precedence over the database)\n" +
		"  - copies the main project's database unchanged (--strip leaves out the data of tables you do not need)\n" +
		"  - runs setup:upgrade and app:config:import when needed and builds the search index, then opens the shop\n\n" +
		"Every step checks the current state first, so running the command again repairs a partially set-up worktree.\n\n" +
		"--strip takes a comma-separated list of table patterns (* is a wildcard) and groups: " +
		strings.Join(worktree.StripGroupNames(), ", ") + ". Stripped tables are created empty.",
	Example: "  magebox worktree create b2b-case\n" +
		"  magebox worktree create hotfix release/2.4\n" +
		"  magebox worktree create qa --strip @development,mailchimp_*",
	Args:         cobra.RangeArgs(1, 2),
	RunE:         runWorktreeCreate,
	SilenceUsage: true, // a failed setup step is not a usage error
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
	worktreeNoOpen    bool
	worktreeStrip     string
	worktreeLinkMedia bool
	worktreeForce     bool
	worktreeRemoveYes bool
)

func init() {
	worktreeCreateCmd.Flags().BoolVar(&worktreeNoOpen, "no-open", false, "Do not open the shop in the browser")
	worktreeCreateCmd.Flags().StringVar(&worktreeStrip, "strip", "", "Copy only the structure of these tables (patterns and @groups, comma-separated)")
	worktreeCreateCmd.Flags().BoolVar(&worktreeLinkMedia, "link-media", false, "Link pub/media to the main project instead of copying it (changes are shared)")
	worktreeRemoveCmd.Flags().BoolVarP(&worktreeForce, "force", "f", false, "Remove even when the worktree has uncommitted changes")
	worktreeRemoveCmd.Flags().BoolVarP(&worktreeRemoveYes, "yes", "y", false, "Do not ask for confirmation")

	worktreeCmd.AddCommand(worktreeCreateCmd)
	worktreeCmd.AddCommand(worktreeListCmd)
	worktreeCmd.AddCommand(worktreeRemoveCmd)
	rootCmd.AddCommand(worktreeCmd)
}

// worktreeSetup holds everything needed to bring a worktree up.
type worktreeSetup struct {
	Name     string
	MainRoot string
	Path     string
	MainCfg  *config.Config
	// Full runs every check. Without it (magebox open <worktree>) the Magento
	// checks only run when the code or configuration changed since they passed.
	Full bool
	// Strip is the strip specification for a database copy made by this run.
	Strip string
	// LinkMedia links the main project's media instead of copying it.
	LinkMedia bool
}

// worktreeContext resolves the main project from the current directory.
func worktreeContext() (mainRoot string, mainCfg *config.Config, ok bool) {
	cwd, err := getCwd()
	if err != nil {
		cli.PrintError("%v", err)
		return "", nil, false
	}
	mainRoot, err = worktree.FindMainRoot(cwd)
	if err != nil {
		cli.PrintError("%v", err)
		return "", nil, false
	}
	mainCfg, ok = loadProjectConfig(mainRoot)
	return mainRoot, mainCfg, ok
}

func runWorktreeCreate(cmd *cobra.Command, args []string) error {
	name := args[0]
	if err := worktree.ValidateName(name); err != nil {
		cli.PrintError("%v", err)
		return nil
	}
	if _, err := worktree.StripPatterns(worktreeStrip); err != nil {
		cli.PrintError("%v", err)
		return nil
	}
	mainRoot, mainCfg, ok := worktreeContext()
	if !ok {
		return nil
	}

	branch := ""
	if len(args) == 2 {
		branch = args[1]
	}

	s := &worktreeSetup{
		Name: name, MainRoot: mainRoot, Path: worktree.Dir(mainRoot, name), MainCfg: mainCfg,
		Full: true, Strip: worktreeStrip, LinkMedia: worktreeLinkMedia,
	}

	cli.PrintTitle("Creating worktree %s", name)
	fmt.Println()

	if err := s.ensureGitWorktree(branch); err != nil {
		cli.PrintError("%v", err)
		return nil
	}
	return s.bringUp(!worktreeNoOpen)
}

// openWorktree brings worktree name up as an isolated project (repairing
// whatever is missing) and opens it in the browser.
func openWorktree(name string) error {
	if err := worktree.ValidateName(name); err != nil {
		cli.PrintError("%v", err)
		return nil
	}
	mainRoot, mainCfg, ok := worktreeContext()
	if !ok {
		return nil
	}
	path := worktree.Dir(mainRoot, name)
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		cli.PrintError("Worktree %q not found in %s; create it with: magebox worktree create %s", name, path, name)
		return nil
	}
	s := &worktreeSetup{Name: name, MainRoot: mainRoot, Path: path, MainCfg: mainCfg}
	return s.bringUp(true)
}

// bringUp runs every setup step after the git worktree exists. Each step checks
// the current state first, so it also repairs a partially set-up worktree.
func (s *worktreeSetup) bringUp(open bool) error {
	cfgChanged, err := s.ensureLocalConfig()
	if err != nil {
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
	phpBin := p.PHPBinary(wtCfg.PHP)
	stateDir := filepath.Join(p.MageBoxDir(), "worktrees")
	statePath := worktree.StatePath(stateDir, wtCfg.DatabaseName())
	state := worktree.LoadState(statePath)
	defer func() {
		if err := state.Save(statePath); err != nil {
			cli.PrintWarning("Could not save worktree state: %v", err)
		}
	}()

	s.ensureDependencies(state)
	s.ensureComposer()

	pairs := s.hostPairs(wtCfg)
	envReady := s.ensureEnvPHP(phpBin, wtCfg, pairs)

	mgr := project.NewManager(p)
	if s.Full || cfgChanged || !worktreeRunning(mgr, s.Path) {
		if err := startProject(mgr, s.Path, false); err != nil {
			return err
		}
		cli.PrintSuccess("Project %s started", cli.Highlight(wtCfg.Name))
	}

	s.ensureRabbitMQ(wtCfg)

	if !envReady {
		// No env.php to start from: MageBox generated one on start, give it the
		// worktree's search index prefix too.
		s.ensureEnvPHP(phpBin, wtCfg, pairs)
	}

	if s.Strip != "" {
		state.Strip = s.Strip
	}
	dbOK, err := s.ensureDatabaseCopy(phpBin, wtCfg, stateDir, state.Strip)
	if err != nil {
		cli.PrintError("%v", err)
		if !errors.Is(err, errCopyInterrupted) {
			cli.PrintInfo("Fix the cause and run the command again; the incomplete copy is removed first")
		}
		return fmt.Errorf("worktree %s is not ready", s.Name)
	}

	if dbOK && wtCfg.IsMagento() {
		if s.Full || worktree.Fingerprint(s.Path) != state.Fingerprint {
			if s.ensureSchemaUpToDate(phpBin) && s.ensureConfigImported(phpBin) {
				// setup:upgrade may update config.php: fingerprint afterwards.
				state.Fingerprint = worktree.Fingerprint(s.Path)
			}
		}
		s.ensureSearchIndex(phpBin, wtCfg)
	}

	fmt.Println()
	cli.PrintSuccess("Worktree %s is ready: %s", cli.Highlight(s.Name), cli.Path(s.Path))
	if !open {
		return nil
	}
	return openProject(s.Path)
}

// worktreeRunning reports whether the worktree project is served: the shared
// services run and its PHP-FPM pool and nginx vhosts exist.
func worktreeRunning(mgr *project.Manager, path string) bool {
	if !projectFullyRunning(mgr, path) {
		return false
	}
	status, err := mgr.Status(path)
	if err != nil {
		return false
	}
	if _, err := os.Stat(status.ConfigPaths.PHPFPMPool); err != nil {
		return false
	}
	return len(status.ConfigPaths.NginxVhosts) > 0
}

// ensureGitWorktree creates the git worktree unless it already exists.
func (s *worktreeSetup) ensureGitWorktree(branch string) error {
	existing, err := worktree.Find(s.MainRoot, s.Path)
	if err != nil {
		return err
	}
	if existing != nil {
		cli.PrintInfo("Git worktree exists: %s (%s)", cli.Path(s.Path), existing.Branch)
		return nil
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

// ensureLocalConfig derives the worktree's .magebox.local.yaml from its
// .magebox.yaml and reports whether the file changed.
func (s *worktreeSetup) ensureLocalConfig() (bool, error) {
	src, err := os.ReadFile(filepath.Join(s.Path, config.ConfigFileName))
	if os.IsNotExist(err) {
		src, err = os.ReadFile(filepath.Join(s.Path, config.ConfigFileNameLegacy))
	}
	if err != nil {
		return false, fmt.Errorf("cannot read %s in worktree: %w", config.ConfigFileName, err)
	}
	out, err := worktree.LocalConfig(src, s.Name)
	if err != nil {
		return false, err
	}
	dest := filepath.Join(s.Path, config.LocalConfigFileName)
	if current, err := os.ReadFile(dest); err == nil && bytes.Equal(current, out) {
		return false, nil
	}
	if err := os.WriteFile(dest, out, 0644); err != nil {
		return false, fmt.Errorf("cannot write %s: %w", config.LocalConfigFileName, err)
	}
	cli.PrintSuccess("Wrote %s", config.LocalConfigFileName)
	return true, nil
}

// ensureGitExclude keeps the worktrees out of the main project's git status
// and the generated .magebox.local.yaml out of the worktree's, so both stay
// clean and the worktree can be removed without --force.
func (s *worktreeSetup) ensureGitExclude() {
	ensureGitExcluded(s.MainRoot, s.MainRoot, ".claude/worktrees/x", "/.claude/worktrees/")
	ensureGitExcluded(s.MainRoot, s.Path, config.LocalConfigFileName, "/"+config.LocalConfigFileName)
}

// ensureGitExcluded adds pattern to the repository's .git/info/exclude unless
// path, checked from dir, is already ignored.
func ensureGitExcluded(mainRoot, dir, path, pattern string) {
	if exec.Command("git", "-C", dir, "check-ignore", "-q", "--no-index", path).Run() == nil {
		return
	}
	excludePath := filepath.Join(mainRoot, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(excludePath), 0755); err != nil {
		return
	}
	f, err := os.OpenFile(excludePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "\n# Added by magebox worktree\n%s\n", pattern)
}

// ensureDependencies clones git-ignored files from the main project, but only
// those the worktree does not have yet: once there, they belong to the worktree
// (composer require, npm install) and are never refilled.
func (s *worktreeSetup) ensureDependencies(state *worktree.State) {
	paths, err := worktree.DependencyPaths(s.MainRoot, s.MainCfg.IsMagento())
	if err != nil {
		cli.PrintWarning("Could not copy files from the main project: %v", err)
		return
	}
	others := 0
	for _, rel := range paths {
		dst := filepath.Join(s.Path, rel)
		switch rel {
		case "vendor":
			// The checkout may track files in vendor/ (.htaccess), so check
			// for an installed vendor/ instead of the directory.
			if fileExists(filepath.Join(dst, "autoload.php")) {
				continue
			}
		case worktree.MediaPath:
			// pub/media holds tracked placeholders too: copy it once.
			if state.MediaCopied {
				if s.LinkMedia {
					cli.PrintInfo("%s is already set up, --link-media has no effect", rel)
				}
				continue
			}
			if s.LinkMedia {
				s.linkMedia(state)
				continue
			}
		default:
			if fileExists(dst) {
				continue
			}
		}

		start := time.Now()
		copied, err := worktree.MergeClone(filepath.Join(s.MainRoot, rel), dst)
		if err != nil {
			cli.PrintWarning("Could not copy %s: %v", rel, err)
			continue
		}
		if rel == worktree.MediaPath {
			state.MediaCopied = true
		}
		if copied == 0 {
			continue
		}
		if rel == "vendor" || rel == worktree.MediaPath || filepath.Base(rel) == "node_modules" {
			cli.PrintSuccess("Copied %s (%s)", rel, time.Since(start).Round(time.Millisecond))
		} else {
			others++
		}
	}
	if others > 0 {
		cli.PrintSuccess("Copied %d other ignored files and directories", others)
	}
}

// linkMedia links the main project's media into the worktree instead of
// copying it.
func (s *worktreeSetup) linkMedia(state *worktree.State) {
	linked, err := worktree.MergeLink(filepath.Join(s.MainRoot, worktree.MediaPath), filepath.Join(s.Path, worktree.MediaPath))
	for _, rel := range linked {
		// An ignore pattern with a trailing slash does not match a link.
		path := filepath.ToSlash(filepath.Join(worktree.MediaPath, rel))
		ensureGitExcluded(s.MainRoot, s.Path, path, "/"+path)
	}
	if err != nil {
		cli.PrintWarning("Could not link %s: %v", worktree.MediaPath, err)
		return
	}
	state.MediaCopied = true
	cli.PrintSuccess("Linked %s to the main project", worktree.MediaPath)
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// ensureComposer runs composer install when vendor/ does not hold exactly the
// packages in the worktree's composer.lock (its branch may lock others).
func (s *worktreeSetup) ensureComposer() {
	if worktree.VendorMatchesLock(s.Path) {
		return
	}
	composerBin, err := exec.LookPath("composer")
	if err != nil {
		cli.PrintWarning("vendor/ does not match composer.lock, but composer is not in PATH: run composer install in %s", s.Path)
		return
	}
	cli.PrintInfo("vendor/ does not match composer.lock, running composer install...")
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
func (s *worktreeSetup) hostPairs(wtCfg *config.Config) []worktree.HostPair {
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
	var pairs []worktree.HostPair
	for _, p := range worktree.HostPairs(hosts, s.Name) {
		if !wtHosts[p.Old] {
			pairs = append(pairs, p)
		}
	}
	return pairs
}

// ensureEnvPHP derives the worktree's env.php from the main project's, so it
// keeps the crypt key and locked config values; like .magebox.local.yaml it is
// derived again on every run. Without a main env.php the worktree's own is
// patched. It returns false when there was no env.php to start from.
func (s *worktreeSetup) ensureEnvPHP(phpBin string, wtCfg *config.Config, pairs []worktree.HostPair) bool {
	target := filepath.Join(s.Path, "app", "etc", "env.php")
	source := filepath.Join(s.MainRoot, "app", "etc", "env.php")
	if !fileExists(source) {
		source = target
		if !fileExists(source) {
			return false
		}
	}

	dbName := wtCfg.DatabaseName()
	changed, err := worktree.PatchEnv(phpBin, worktree.EnvPatch{
		Source:      source,
		Target:      target,
		DBName:      dbName,
		CachePrefix: worktree.CachePrefix(dbName),
		IndexPrefix: worktree.IndexPrefix(dbName),
		AMQPVhost:   worktreeVhost(wtCfg),
		Hosts:       pairs,
		BaseURLs:    worktree.BaseURLs(wtCfg.Domains),
	})
	if err != nil {
		cli.PrintWarning("Could not write app/etc/env.php: %v", err)
		return false
	}
	if changed {
		cli.PrintSuccess("Wrote app/etc/env.php (database %s, index prefix %s, base URLs for %d domains)",
			dbName, worktree.IndexPrefix(dbName), len(wtCfg.Domains))
	}
	return true
}

// worktreeVhost returns the worktree's RabbitMQ virtual host, or "" when the
// project does not use RabbitMQ.
func worktreeVhost(cfg *config.Config) string {
	if !cfg.Services.HasRabbitMQ() {
		return ""
	}
	return cfg.DatabaseName()
}

// rabbitMQ returns a client for the shared RabbitMQ container's management API.
func rabbitMQ() *worktree.RabbitMQ {
	return &worktree.RabbitMQ{
		BaseURL:  "http://127.0.0.1:15672",
		User:     docker.DefaultRabbitMQUser,
		Password: docker.DefaultRabbitMQPass,
	}
}

// ensureRabbitMQ creates the worktree's RabbitMQ virtual host, which env.php
// points to, so its queues are not shared with the main project.
func (s *worktreeSetup) ensureRabbitMQ(wtCfg *config.Config) {
	vhost := worktreeVhost(wtCfg)
	if vhost == "" {
		return
	}
	created, err := rabbitMQ().EnsureVhost(vhost)
	if err != nil {
		cli.PrintWarning("Could not set up RabbitMQ vhost %s: %v", vhost, err)
		return
	}
	if created {
		cli.PrintSuccess("Created RabbitMQ vhost %s", vhost)
	}
}

// queryTrimmed runs SQL on db and returns its output without outer whitespace.
func queryTrimmed(db *database.Instance, sql string) (string, error) {
	out, err := db.Query("", sql)
	return strings.TrimSpace(out), err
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

// sqlString quotes s as a MySQL string literal.
func sqlString(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// mainDatabaseNames returns the names the main project's database goes by: the
// one in its env.php and the one MageBox derives from its config.
func (s *worktreeSetup) mainDatabaseNames(phpBin string) []string {
	names := []string{s.MainCfg.DatabaseName()}
	if env := worktree.EnvDatabaseName(phpBin, filepath.Join(s.MainRoot, "app", "etc", "env.php")); env != "" {
		names = append([]string{env}, names...)
	}
	return names
}

// ensureDatabaseCopy copies the main project's database into the worktree's
// database when that one has no tables yet. The copy is not modified: every
// worktree-specific setting lives in env.php, which takes precedence.
//
// A marker file in stateDir exists while a copy is in progress. If it is still
// there on the next run, the copy failed or was interrupted: the incomplete
// database is dropped and copied again. It returns false, without an error,
// when the project has no database to copy.
func (s *worktreeSetup) ensureDatabaseCopy(phpBin string, wtCfg *config.Config, stateDir, strip string) (bool, error) {
	db, err := wtCfg.Services.Database()
	if err != nil || db == nil {
		return false, err
	}
	if db.Engine.Family() != database.MySQLFamily {
		cli.PrintInfo("Copying a %s database is not supported yet, the worktree starts with an empty one", db.Engine.DisplayName())
		return false, nil
	}
	target := wtCfg.DatabaseName()
	mainNames := s.mainDatabaseNames(phpBin)
	source := mainNames[0]
	for _, n := range mainNames {
		if n == target {
			return false, fmt.Errorf("worktree database %s is the main project's database, refusing to copy", target)
		}
	}

	marker := filepath.Join(stateDir, target+".copying")
	if fileExists(marker) {
		cli.PrintWarning("The previous copy into %s did not finish, dropping it", target)
		if err := db.DropDatabase(target); err != nil {
			return false, fmt.Errorf("dropping incomplete database %s: %w", target, err)
		}
	}

	count, err := queryTrimmed(db, fmt.Sprintf(
		"SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = %s", sqlString(target)))
	if err != nil {
		return false, fmt.Errorf("inspecting database %s: %w", target, err)
	}
	if count != "0" {
		_ = os.Remove(marker)
		if s.Full {
			cli.PrintInfo("Database %s already has data, not copying", target)
		}
		return true, nil
	}

	if err := os.MkdirAll(stateDir, 0755); err != nil {
		return false, err
	}
	if err := os.WriteFile(marker, []byte(source+"\n"), 0644); err != nil {
		return false, err
	}
	if err := copyDatabase(db, source, target, strip); err != nil {
		if dropErr := db.DropDatabase(target); dropErr == nil {
			_ = os.Remove(marker)
		}
		if errors.Is(err, errCopyInterrupted) {
			return false, err
		}
		return false, fmt.Errorf("copying database %s to %s failed: %w", source, target, err)
	}
	_ = os.Remove(marker)
	return true, nil
}

// errCopyInterrupted is returned when the user interrupts a database copy.
var errCopyInterrupted = errors.New("database copy interrupted; the incomplete copy was removed")

// dumpArgs returns the command for a consistent dump of source with extra
// options, limited to tables when any are given.
func dumpArgs(db *database.Instance, source string, options, tables []string) []string {
	base := db.Engine.DumpArgs(db.Version, source, true)
	last := len(base) - 1 // the database name
	args := append(append([]string{}, base[:last]...), options...)
	return append(append(args, base[last]), tables...)
}

// copyDatabase copies source into target inside the database container. Tables
// matching strip are copied without their data. On Ctrl-C it stops the copy,
// also inside the container, and returns errCopyInterrupted.
func copyDatabase(db *database.Instance, source, target, strip string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The dump runs with --force, which hides that the database is missing.
	exists, err := db.DatabaseExists(source)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("database %s does not exist in %s", source, db.ContainerName())
	}
	if _, err := db.CreateDatabase(target); err != nil {
		return err
	}

	var stripped []string
	if strip != "" {
		patterns, err := worktree.StripPatterns(strip)
		if err != nil {
			return err
		}
		out, err := queryTrimmed(db, fmt.Sprintf(
			"SELECT table_name FROM information_schema.tables WHERE table_schema = %s AND table_type = 'BASE TABLE'",
			sqlString(source)))
		if err != nil {
			return fmt.Errorf("listing tables of %s: %w", source, err)
		}
		stripped = worktree.MatchTables(strings.Fields(out), patterns)
	}

	if len(stripped) > 0 {
		cli.PrintInfo("Copying database %s to %s (structure only for %d tables)...", source, target, len(stripped))
	} else {
		cli.PrintInfo("Copying database %s to %s...", source, target)
	}
	start := time.Now()

	options := []string{"--quick", "--routines", "--triggers",
		// Skip tables that cannot be dumped (e.g. orphaned in the data dictionary)
		// instead of aborting the whole copy; they are reported below.
		"--force"}
	for _, t := range stripped {
		options = append(options, "--ignore-table="+source+"."+t)
	}
	if err := pipeDump(ctx, db, dumpArgs(db, source, options, nil), target, "Copying"); err != nil {
		return interrupted(ctx, db, source, target, err)
	}
	if len(stripped) > 0 {
		if err := pipeDump(ctx, db, dumpArgs(db, source, []string{"--no-data"}, stripped), target, "Structure"); err != nil {
			return interrupted(ctx, db, source, target, err)
		}
	}
	cli.PrintSuccess("Database copied in %s", time.Since(start).Round(time.Second))
	return nil
}

// interrupted turns err into errCopyInterrupted when the user interrupted the
// copy, after ending the dump and import inside the container: stopping the
// local docker exec processes does not stop those.
func interrupted(ctx context.Context, db *database.Instance, source, target string, err error) error {
	if ctx.Err() == nil {
		return err
	}
	fmt.Println()
	cli.PrintWarning("Interrupted, stopping the copy...")
	// docker exec connects over the container's socket (host "localhost");
	// PHP connects over TCP, so the main project's connections are spared.
	ids, qErr := queryTrimmed(db, fmt.Sprintf(
		"SELECT id FROM information_schema.processlist WHERE id <> CONNECTION_ID() AND host = 'localhost' AND db IN (%s, %s)",
		sqlString(source), sqlString(target)))
	if qErr == nil {
		for _, id := range strings.Fields(ids) {
			_, _ = queryTrimmed(db, "KILL "+id)
		}
	}
	return errCopyInterrupted
}

// pipeDump streams the output of the dump command into the target database inside the
// database container, showing progress.
func pipeDump(ctx context.Context, db *database.Instance, dumpCmd []string, target, label string) error {
	dump := exec.CommandContext(ctx, "docker", db.Exec(false, false, dumpCmd...).Args[1:]...)
	restore := exec.CommandContext(ctx, "docker", db.ImportCmd(target).Args[1:]...)
	// Keep Ctrl-C from the terminal away from docker: copyDatabase handles it.
	dump.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	restore.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	var dumpErr, restoreErr bytes.Buffer
	dump.Stderr = &dumpErr
	restore.Stderr = &restoreErr

	stdout, err := dump.StdoutPipe()
	if err != nil {
		return err
	}
	bar := progress.NewBar(label)
	tail := &worktree.TailBuffer{Max: 512}
	restore.Stdin = progress.NewReader(io.TeeReader(bufio.NewReaderSize(stdout, 1<<20), tail), 0, bar.Update)

	if err := dump.Start(); err != nil {
		return err
	}
	runErr := restore.Run()
	if runErr != nil {
		_ = dump.Process.Kill()
		_, _ = io.Copy(io.Discard, stdout)
	}
	waitErr := dump.Wait()
	bar.Finish()

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if runErr != nil {
		return fmt.Errorf("import: %v %s", runErr, filterPasswordWarning(restoreErr.String()))
	}
	if waitErr != nil {
		if !worktree.DumpCompleted(tail.Bytes()) {
			return fmt.Errorf("dump: %v %s", waitErr, filterPasswordWarning(dumpErr.String()))
		}
		// --force: the dump finished, but some tables could not be dumped.
		for _, line := range strings.Split(filterPasswordWarning(dumpErr.String()), "\n") {
			if line != "" {
				cli.PrintWarning("Skipped: %s", line)
			}
		}
	}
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
// different database schema than the copied database has. It reports whether
// the schema is up to date afterwards.
func (s *worktreeSetup) ensureSchemaUpToDate(phpBin string) bool {
	c := exec.Command(phpBin, "bin/magento", "setup:db:status")
	c.Dir = s.Path
	if c.Run() == nil {
		return true
	}
	cli.PrintInfo("Database schema needs an upgrade, running setup:upgrade...")
	if err := s.runMagento(phpBin, "setup:upgrade", "--keep-generated"); err != nil {
		cli.PrintWarning("setup:upgrade failed: %v", err)
		return false
	}
	return true
}

// ensureConfigImported runs app:config:import when the configuration in
// env.php (derived for the worktree) differs from what Magento has imported.
// It reports whether the configuration is imported afterwards.
func (s *worktreeSetup) ensureConfigImported(phpBin string) bool {
	c := exec.Command(phpBin, "bin/magento", "app:config:status")
	c.Dir = s.Path
	if c.Run() == nil {
		return true
	}
	cli.PrintInfo("Importing the worktree configuration (app:config:import)...")
	if err := s.runMagento(phpBin, "app:config:import", "--no-interaction"); err != nil {
		cli.PrintWarning("app:config:import failed: %v", err)
		return false
	}
	return true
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

// ensureSearchIndex builds the worktree's catalog search index when it has none.
func (s *worktreeSetup) ensureSearchIndex(phpBin string, wtCfg *config.Config) {
	port := searchPort(wtCfg)
	if port == 0 {
		return
	}
	prefix := worktree.IndexPrefix(wtCfg.DatabaseName())
	if indexes, err := worktree.SearchIndexes(port, prefix); err == nil && len(indexes) > 0 {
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
	mainRoot, err := worktree.FindMainRoot(cwd)
	if err != nil {
		cli.PrintError("%v", err)
		return nil
	}
	worktrees, err := worktree.List(mainRoot)
	if err != nil {
		cli.PrintError("%v", err)
		return nil
	}

	prefix := worktree.Root(mainRoot) + string(filepath.Separator)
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
	if err := worktree.ValidateName(name); err != nil {
		cli.PrintError("%v", err)
		return nil
	}
	mainRoot, mainCfg, ok := worktreeContext()
	if !ok {
		return nil
	}
	path := worktree.Dir(mainRoot, name)

	existing, err := worktree.Find(mainRoot, path)
	if err != nil {
		cli.PrintError("%v", err)
		return nil
	}
	if existing == nil {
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

	p, err := getPlatform()
	if err != nil {
		return err
	}
	s := &worktreeSetup{Name: name, MainRoot: mainRoot, Path: path, MainCfg: mainCfg}

	wtCfg, cfgErr := config.LoadFromPath(path)
	dbName := worktree.DatabaseName(mainCfg.DatabaseName(), name)
	if cfgErr == nil && wtCfg.Database != "" {
		dbName = wtCfg.DatabaseName()
	}
	for _, n := range s.mainDatabaseNames(p.PHPBinary(mainCfg.PHP)) {
		if n == dbName {
			cli.PrintError("Database %s belongs to the main project; remove the worktree with git instead", dbName)
			return nil
		}
	}

	if !worktreeRemoveYes {
		fmt.Printf("This removes %s, database %s and its search indexes. Continue? [y/N]: ",
			cli.Path(path), cli.Highlight(dbName))
		var confirm string
		_, _ = fmt.Scanln(&confirm)
		if confirm != "y" && confirm != "Y" {
			cli.PrintInfo("Aborted")
			return nil
		}
	}

	if cfgErr == nil {
		if err := project.NewManager(p).Stop(path); err != nil {
			cli.PrintWarning("Stopping project: %v", err)
		} else {
			cli.PrintSuccess("Project %s stopped", wtCfg.Name)
		}

		if db, err := wtCfg.Services.Database(); err == nil && db != nil {
			if err := db.DropDatabase(dbName); err != nil {
				cli.PrintWarning("Dropping database %s: %v", dbName, err)
			} else {
				cli.PrintSuccess("Database %s dropped", dbName)
			}
		}

		if port := searchPort(wtCfg); port != 0 {
			prefix := worktree.IndexPrefix(dbName)
			if n, err := worktree.RemoveSearchIndexes(port, prefix); err != nil {
				cli.PrintWarning("Removing search indexes: %v", err)
			} else if n > 0 {
				cli.PrintSuccess("Removed %d search indexes (%s_*)", n, prefix)
			}
		}
	}

	if cfgErr == nil && wtCfg.Services.HasRabbitMQ() {
		if removed, err := rabbitMQ().DeleteVhost(dbName); err != nil {
			cli.PrintWarning("Removing RabbitMQ vhost %s: %v", dbName, err)
		} else if removed {
			cli.PrintSuccess("RabbitMQ vhost %s removed", dbName)
		}
	}

	stateDir := filepath.Join(p.MageBoxDir(), "worktrees")
	_ = os.Remove(worktree.StatePath(stateDir, dbName))
	_ = os.Remove(filepath.Join(stateDir, dbName+".copying"))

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
