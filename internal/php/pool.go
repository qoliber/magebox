package php

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"text/template"

	"qoliber/magebox/internal/config"
	"qoliber/magebox/internal/lib"
	"qoliber/magebox/internal/platform"
)

//go:embed templates/pool.conf.tmpl
var poolTemplateEmbed string

//go:embed templates/php-fpm.conf.tmpl
var fpmConfigTemplateEmbed string

//go:embed templates/mailpit-sendmail.sh
var mailpitSendmailScriptEmbed string

func init() {
	// Register embedded templates as fallbacks
	lib.RegisterFallbackTemplate(lib.TemplatePHP, "pool.conf.tmpl", poolTemplateEmbed)
	lib.RegisterFallbackTemplate(lib.TemplatePHP, "php-fpm.conf.tmpl", fpmConfigTemplateEmbed)
	lib.RegisterFallbackTemplate(lib.TemplatePHP, "mailpit-sendmail.sh", mailpitSendmailScriptEmbed)
}

// Mailpit SMTP configuration constants
const (
	MailpitSMTPHost = "127.0.0.1"
	MailpitSMTPPort = 1025
	MailpitWebHost  = "127.0.0.1"
	MailpitWebPort  = 8025
)

// Template variables available in pool.conf.tmpl:
// - ProjectName: Name of the project (e.g., "mystore")
// - PHPVersion: PHP version (e.g., "8.2")
// - SocketPath: Path to PHP-FPM socket (e.g., "/tmp/magebox/mystore-php8.2.sock")
// - LogPath: Path to PHP-FPM error log (e.g., "~/.magebox/logs/php-fpm/mystore-error.log")
// - User: System user running PHP-FPM (e.g., "jakub")
// - Group: System group running PHP-FPM (e.g., "staff")
// - PMMode: Process manager mode ("static", "dynamic" or "ondemand")
// - MaxChildren: Maximum number of child processes
// - StartServers: Number of child processes created on startup (dynamic only)
// - MinSpareServers: Minimum number of idle server processes (dynamic only)
// - MaxSpareServers: Maximum number of idle server processes (dynamic only)
// - MaxRequests: Number of requests each child process should execute before respawning
// - ProcessIdleTimeout: Idle worker lifetime before termination (ondemand only)
// - Env: Map of environment variables to set (e.g., {"MAGE_MODE": "developer"})
// - PHPINI: Map of PHP INI overrides (e.g., {"opcache.enable": "0"})

// PoolGenerator generates PHP-FPM pool configurations
type PoolGenerator struct {
	platform     *platform.Platform
	basePoolsDir string // Base pools directory (version subdirs will be created)
	runDir       string
	systemINIMgr *SystemINIManager
}

// GenerateResult contains the result of pool generation
type GenerateResult struct {
	PoolPath         string            // Path to generated pool config
	SystemINIPath    string            // Path to system INI (if system settings were written)
	SystemSettings   map[string]string // System settings that were applied
	PoolSettings     map[string]string // Pool settings that were applied
	PreviousOwner    *SystemINIOwner   // Previous owner if system settings were overwritten
	SystemINIChanged bool              // True if system INI was modified
}

// PoolConfig contains all data needed to generate a PHP-FPM pool
type PoolConfig struct {
	ProjectName     string
	ProjectPath     string
	PHPVersion      string
	SocketPath      string
	LogPath         string
	User            string
	Group           string
	PMMode          string
	MaxChildren     int
	StartServers    int
	MinSpareServers int
	MaxSpareServers int
	MaxRequests     int
	// ProcessIdleTimeout is rendered only when PMMode is "ondemand".
	ProcessIdleTimeout string
	Env                map[string]string
	PHPINI             map[string]string
	HasMailpit         bool
	SendmailPath       string
}

// defaultPHPINI returns the default PHP INI settings for Magento
func defaultPHPINI() map[string]string {
	return map[string]string{
		// OPcache disabled by default for development (avoids JIT segfaults, stale cache issues)
		"opcache.enable":     "0",
		"opcache.enable_cli": "0",
		"opcache.jit":        "off",
		// Realpath cache
		"realpath_cache_size": "10M",
		"realpath_cache_ttl":  "7200",
	}
}

// mergePHPINI merges custom PHPINI settings over defaults
// Custom settings override defaults
func mergePHPINI(custom map[string]string) map[string]string {
	merged := defaultPHPINI()
	for k, v := range custom {
		merged[k] = v
	}
	return merged
}

// GetMergedPHPINI returns the merged PHP INI settings (defaults + custom)
// Exported for use by CLI commands
func GetMergedPHPINI(custom map[string]string) map[string]string {
	return mergePHPINI(custom)
}

// GetDefaultPHPINI returns the default PHP INI settings
// Exported for use by CLI commands
func GetDefaultPHPINI() map[string]string {
	return defaultPHPINI()
}

// NewPoolGenerator creates a new pool generator
func NewPoolGenerator(p *platform.Platform) *PoolGenerator {
	return &PoolGenerator{
		platform:     p,
		basePoolsDir: filepath.Join(p.MageBoxDir(), "php", "pools"),
		runDir:       filepath.Join(p.MageBoxDir(), "run"),
		systemINIMgr: NewSystemINIManager(p),
	}
}

// GetSystemINIManager returns the system INI manager
func (g *PoolGenerator) GetSystemINIManager() *SystemINIManager {
	return g.systemINIMgr
}

// getVersionPoolsDir returns the version-specific pools directory
func (g *PoolGenerator) getVersionPoolsDir(phpVersion string) string {
	return filepath.Join(g.basePoolsDir, phpVersion)
}

// Generate generates a PHP-FPM pool configuration for a project
// This is a convenience wrapper around GenerateWithResult that discards the detailed result
//
// pm may be nil, in which case the built-in process manager defaults are used.
func (g *PoolGenerator) Generate(projectName, projectPath, phpVersion string, env map[string]string, phpIni map[string]string, hasMailpit bool, pm *config.ResolvedPM) error {
	_, err := g.GenerateWithResult(projectName, projectPath, phpVersion, env, phpIni, hasMailpit, pm)
	return err
}

// GenerateWithResult generates a PHP-FPM pool configuration and returns detailed results
// including information about system INI settings and ownership changes
//
// pm may be nil, in which case the built-in process manager defaults are used.
func (g *PoolGenerator) GenerateWithResult(projectName, projectPath, phpVersion string, env map[string]string, phpIni map[string]string, hasMailpit bool, pm *config.ResolvedPM) (*GenerateResult, error) {
	result := &GenerateResult{}

	// Ensure version-specific pools directory exists
	versionPoolsDir := g.getVersionPoolsDir(phpVersion)
	if err := os.MkdirAll(versionPoolsDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create pools directory: %w", err)
	}
	if err := os.MkdirAll(g.runDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create run directory: %w", err)
	}

	// Create logs directory
	logsDir := filepath.Join(g.platform.MageBoxDir(), "logs", "php-fpm")
	if err := os.MkdirAll(logsDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create logs directory: %w", err)
	}

	// Setup Mailpit sendmail wrapper if Mailpit is enabled
	var sendmailPath string
	if hasMailpit {
		var err error
		sendmailPath, err = g.setupMailpitSendmail()
		if err != nil {
			return nil, fmt.Errorf("failed to setup mailpit sendmail: %w", err)
		}

		// Add Mailpit environment variables
		if env == nil {
			env = make(map[string]string)
		}
		env["MAILPIT_HOST"] = MailpitSMTPHost
		env["MAILPIT_PORT"] = fmt.Sprintf("%d", MailpitSMTPPort)
	}

	// Merge with defaults and separate system vs pool settings
	mergedINI := mergePHPINI(phpIni)
	systemSettings, poolSettings := SeparateSettings(mergedINI)
	result.SystemSettings = systemSettings
	result.PoolSettings = poolSettings

	// Handle PHP_INI_SYSTEM settings (global, affects all projects)
	if len(systemSettings) > 0 {
		previousOwner, err := g.systemINIMgr.WriteSystemINI(phpVersion, projectName, projectPath, systemSettings)
		if err != nil {
			return nil, fmt.Errorf("failed to write system INI: %w", err)
		}
		result.SystemINIPath = g.systemINIMgr.GetSystemINIPath(phpVersion)
		result.PreviousOwner = previousOwner
		result.SystemINIChanged = previousOwner != nil
	}

	pmSettings := config.DefaultResolvedPM()
	if pm != nil {
		pmSettings = *pm
	}

	cfg := PoolConfig{
		ProjectName:        projectName,
		ProjectPath:        projectPath,
		PHPVersion:         phpVersion,
		SocketPath:         g.GetSocketPath(projectName, phpVersion),
		LogPath:            filepath.Join(logsDir, projectName+"-error.log"),
		User:               getCurrentUser(),
		Group:              getCurrentGroup(),
		PMMode:             pmSettings.Mode,
		MaxChildren:        pmSettings.MaxChildren,
		StartServers:       pmSettings.StartServers,
		MinSpareServers:    pmSettings.MinSpareServers,
		MaxSpareServers:    pmSettings.MaxSpareServers,
		MaxRequests:        pmSettings.MaxRequests,
		ProcessIdleTimeout: pmSettings.ProcessIdleTimeout,
		Env:                env,
		PHPINI:             poolSettings, // Only pool-level settings go in pool config
		HasMailpit:         hasMailpit,
		SendmailPath:       sendmailPath,
	}

	content, err := g.renderPool(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to render pool config: %w", err)
	}

	poolFile := filepath.Join(versionPoolsDir, fmt.Sprintf("%s.conf", projectName))
	if err := os.WriteFile(poolFile, []byte(content), 0644); err != nil {
		return nil, fmt.Errorf("failed to write pool file: %w", err)
	}
	result.PoolPath = poolFile

	// Clean up old pool configs from other PHP versions (project can only use one version)
	if err := g.removeOldVersionPools(projectName, phpVersion); err != nil {
		// Log but don't fail - old pools won't cause issues, just clutter
		fmt.Printf("[WARN] Failed to remove old version pool configs: %v\n", err)
	}

	return result, nil
}

// removeOldVersionPools removes pool configs for a project from other PHP version directories
func (g *PoolGenerator) removeOldVersionPools(projectName, currentVersion string) error {
	entries, err := os.ReadDir(g.basePoolsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	poolFileName := fmt.Sprintf("%s.conf", projectName)
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == currentVersion {
			continue
		}
		oldPoolFile := filepath.Join(g.basePoolsDir, entry.Name(), poolFileName)
		if _, err := os.Stat(oldPoolFile); err == nil {
			if err := os.Remove(oldPoolFile); err != nil {
				return err
			}
		}
	}
	return nil
}

// setupMailpitSendmail creates the Mailpit sendmail wrapper script
func (g *PoolGenerator) setupMailpitSendmail() (string, error) {
	binDir := filepath.Join(g.platform.MageBoxDir(), "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create bin directory: %w", err)
	}

	sendmailPath := filepath.Join(binDir, "mailpit-sendmail")

	// Load sendmail script from lib (with embedded fallback)
	script, err := lib.GetTemplate(lib.TemplatePHP, "mailpit-sendmail.sh")
	if err != nil {
		return "", fmt.Errorf("failed to load mailpit-sendmail script: %w", err)
	}

	// Write the sendmail wrapper script
	if err := os.WriteFile(sendmailPath, []byte(script), 0755); err != nil {
		return "", fmt.Errorf("failed to write mailpit-sendmail script: %w", err)
	}

	return sendmailPath, nil
}

// Remove removes the pool configuration for a project from all version directories
func (g *PoolGenerator) Remove(projectName string) error {
	entries, err := os.ReadDir(g.basePoolsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	poolFileName := fmt.Sprintf("%s.conf", projectName)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		poolFile := filepath.Join(g.basePoolsDir, entry.Name(), poolFileName)
		if err := os.Remove(poolFile); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// GetSocketPath returns the socket path for a project
func (g *PoolGenerator) GetSocketPath(projectName, phpVersion string) string {
	return filepath.Join(g.runDir, fmt.Sprintf("%s-php%s.sock", projectName, phpVersion))
}

// PoolsDir returns the base pools directory path
func (g *PoolGenerator) PoolsDir() string {
	return g.basePoolsDir
}

// PoolsDirForVersion returns the version-specific pools directory path
func (g *PoolGenerator) PoolsDirForVersion(phpVersion string) string {
	return g.getVersionPoolsDir(phpVersion)
}

// RunDir returns the run directory path
func (g *PoolGenerator) RunDir() string {
	return g.runDir
}

// ListPools returns all pool configuration files across all versions
func (g *PoolGenerator) ListPools() ([]string, error) {
	pattern := filepath.Join(g.basePoolsDir, "*", "*.conf")
	return filepath.Glob(pattern)
}

// ListPoolsForVersion returns pool configuration files for a specific PHP version
func (g *PoolGenerator) ListPoolsForVersion(phpVersion string) ([]string, error) {
	pattern := filepath.Join(g.getVersionPoolsDir(phpVersion), "*.conf")
	return filepath.Glob(pattern)
}

// renderPool renders the pool template
func (g *PoolGenerator) renderPool(cfg PoolConfig) (string, error) {
	// Load template from lib (with embedded fallback)
	tmplContent, err := lib.GetTemplate(lib.TemplatePHP, "pool.conf.tmpl")
	if err != nil {
		return "", fmt.Errorf("failed to load pool template: %w", err)
	}

	tmpl, err := template.New("pool").Parse(tmplContent)
	if err != nil {
		return "", err
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, cfg); err != nil {
		return "", err
	}

	return buf.String(), nil
}

// getCurrentUser returns the current user
func getCurrentUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	name := os.Getenv("USER")
	if name == "" {
		name = os.Getenv("LOGNAME")
	}
	if name == "" {
		name = "www-data"
	}
	return name
}

// getCurrentGroup returns the current user's primary group name.
//
// It resolves the group by GID via os/user rather than assuming the group
// name matches the username. On many Linux distributions those are identical
// (the USERGROUPS_ENAB / "user private group" convention), but this is not
// guaranteed — administrators commonly rename the primary group or assign a
// shared primary group. When that happens, assuming group == username
// produces a php-fpm pool config that fails to start with
// "cannot get gid for group 'username'".
func getCurrentGroup() string {
	u, err := user.Current()
	if err == nil && u.Gid != "" {
		if g, gerr := user.LookupGroupId(u.Gid); gerr == nil && g.Name != "" {
			return g.Name
		}
	}

	// Fallbacks if os/user lookup fails (e.g. no nsswitch resolution).
	name := getCurrentUser()
	if name == "www-data" {
		return "www-data"
	}
	if runtime.GOOS == "darwin" {
		return "staff"
	}
	return name
}

// FPMConfig contains data for generating the master php-fpm.conf
type FPMConfig struct {
	PHPVersion   string
	PIDPath      string
	ErrorLogPath string
	PoolsDir     string
}

// FPMController manages PHP-FPM service for a specific version
type FPMController struct {
	platform *platform.Platform
	version  string
}

// NewFPMController creates a new PHP-FPM controller
func NewFPMController(p *platform.Platform, version string) *FPMController {
	return &FPMController{
		platform: p,
		version:  version,
	}
}

// useSystemd returns true if we should use systemd for PHP-FPM management
// NOTE: On Fedora/RHEL with SELinux, using systemd causes PHP-FPM to run with
// httpd_t context which restricts access to user home directories. For this
// reason, we disable systemd on Fedora and use direct process control.
// Debian/Ubuntu use AppArmor which doesn't have this restriction.
func (c *FPMController) useSystemd() bool {
	if runtime.GOOS != "linux" {
		return false
	}

	// Fedora/RHEL: SELinux httpd_t context blocks access to user_home_t
	// Use direct process management instead
	if c.platform.LinuxDistro == platform.DistroFedora {
		return false
	}

	// Arch: single PHP version, direct management is simpler
	if c.platform.LinuxDistro == platform.DistroArch {
		return false
	}

	// Debian/Ubuntu: AppArmor is permissive, systemd works fine
	if c.platform.LinuxDistro == platform.DistroDebian {
		// Check if systemctl exists and service is available
		if _, err := exec.LookPath("systemctl"); err != nil {
			return false
		}

		serviceName := c.getSystemdServiceName()
		cmd := exec.Command("systemctl", "list-unit-files", serviceName+".service", "--no-pager")
		output, err := cmd.Output()
		if err != nil {
			return false
		}
		return strings.Contains(string(output), serviceName)
	}

	// Unknown distro: use direct management to be safe
	return false
}

// getSystemdServiceName returns the systemd service name for this PHP version
func (c *FPMController) getSystemdServiceName() string {
	versionNoDot := strings.ReplaceAll(c.version, ".", "")

	switch c.platform.LinuxDistro {
	case platform.DistroFedora:
		// Remi: php83-php-fpm
		return fmt.Sprintf("php%s-php-fpm", versionNoDot)
	case platform.DistroArch:
		// Arch: php-fpm (single version)
		return "php-fpm"
	default:
		// Debian/Ubuntu: php8.3-fpm
		return fmt.Sprintf("php%s-fpm", c.version)
	}
}

// getPIDPath returns the path to the PID file for this PHP version
func (c *FPMController) getPIDPath() string {
	return filepath.Join(c.platform.MageBoxDir(), "run", fmt.Sprintf("php-fpm-%s.pid", c.version))
}

// getConfigPath returns the path to the php-fpm.conf for this PHP version
func (c *FPMController) getConfigPath() string {
	return filepath.Join(c.platform.MageBoxDir(), "php", fmt.Sprintf("php-fpm-%s.conf", c.version))
}

// getErrorLogPath returns the path to the error log for this PHP version
func (c *FPMController) getErrorLogPath() string {
	return filepath.Join(c.platform.MageBoxDir(), "logs", "php-fpm", fmt.Sprintf("php%s-error.log", c.version))
}

// getPoolsDir returns the path to the pools directory
func (c *FPMController) getPoolsDir() string {
	return filepath.Join(c.platform.MageBoxDir(), "php", "pools", c.version)
}

// getBinaryPath returns the path to php-fpm binary for this version
func (c *FPMController) getBinaryPath() string {
	// Use platform's distribution-aware path detection
	return c.platform.PHPFPMBinary(c.version)
}

// master returns the MageBox-managed master for this PHP version.
func (c *FPMController) master() fpmMaster {
	return fpmMaster{pidPath: c.getPIDPath(), configPath: c.getConfigPath()}
}

// GenerateConfig generates the master php-fpm.conf for MageBox
func (c *FPMController) GenerateConfig() error {
	// Ensure directories exist
	configDir := filepath.Dir(c.getConfigPath())
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}

	runDir := filepath.Dir(c.getPIDPath())
	if err := os.MkdirAll(runDir, 0755); err != nil {
		return fmt.Errorf("failed to create run directory: %w", err)
	}

	logDir := filepath.Dir(c.getErrorLogPath())
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return fmt.Errorf("failed to create log directory: %w", err)
	}

	poolsDir := c.getPoolsDir()
	if err := os.MkdirAll(poolsDir, 0755); err != nil {
		return fmt.Errorf("failed to create pools directory: %w", err)
	}

	cfg := FPMConfig{
		PHPVersion:   c.version,
		PIDPath:      c.getPIDPath(),
		ErrorLogPath: c.getErrorLogPath(),
		PoolsDir:     poolsDir,
	}

	// Load template from lib (with embedded fallback)
	tmplContent, err := lib.GetTemplate(lib.TemplatePHP, "php-fpm.conf.tmpl")
	if err != nil {
		return fmt.Errorf("failed to load fpm config template: %w", err)
	}

	tmpl, err := template.New("fpm").Parse(tmplContent)
	if err != nil {
		return fmt.Errorf("failed to parse fpm config template: %w", err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, cfg); err != nil {
		return fmt.Errorf("failed to execute fpm config template: %w", err)
	}

	return os.WriteFile(c.getConfigPath(), buf.Bytes(), 0644)
}

// Reload reloads PHP-FPM configuration
func (c *FPMController) Reload() error {
	if c.useSystemd() {
		// Use systemctl reload on Linux
		serviceName := c.getSystemdServiceName()
		cmd := exec.Command("sudo", "systemctl", "reload", serviceName)
		if output, err := cmd.CombinedOutput(); err != nil {
			// If reload fails, try restart
			cmd = exec.Command("sudo", "systemctl", "restart", serviceName)
			if restartOutput, restartErr := cmd.CombinedOutput(); restartErr != nil {
				return fmt.Errorf("failed to reload php-fpm: %w\nReload output: %s\nRestart output: %s", restartErr, output, restartOutput)
			}
		}
		return nil
	}

	// MageBox's own master: reload it, or start it when it is not running
	if !c.IsRunning() {
		return c.Start()
	}
	if err := c.master().reload(); err != nil {
		return fmt.Errorf("failed to reload php-fpm: %w", err)
	}
	return nil
}

// Restart performs a full restart of PHP-FPM (not just a reload).
//
// A reload (SIGUSR2) recycles workers but keeps the master process — so master-level
// state such as the loaded zend_extension config, opcache initialization, and
// opcache.preload are NOT re-evaluated. When something that only takes effect at
// master startup changes (notably opcache.preload), callers need this Restart instead.
func (c *FPMController) Restart() error {
	if c.useSystemd() {
		serviceName := c.getSystemdServiceName()
		cmd := exec.Command("sudo", "systemctl", "restart", serviceName)
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("failed to restart php-fpm: %w\nOutput: %s", err, output)
		}
		return nil
	}

	// macOS / non-systemd: stop then start so the master is re-execed.
	if err := c.Stop(); err != nil {
		return fmt.Errorf("failed to stop php-fpm: %w", err)
	}
	return c.Start()
}

// Start starts PHP-FPM service
func (c *FPMController) Start() error {
	if c.useSystemd() {
		// Use systemctl start on Linux
		serviceName := c.getSystemdServiceName()

		// Check if already running
		if c.IsRunning() {
			return nil
		}

		cmd := exec.Command("sudo", "systemctl", "start", serviceName)
		output, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("failed to start php-fpm (%s): %w\nOutput: %s", serviceName, err, output)
		}
		return nil
	}

	// macOS: start dedicated MageBox PHP-FPM process
	if c.IsRunning() {
		return nil
	}

	// Generate config
	if err := c.GenerateConfig(); err != nil {
		return fmt.Errorf("failed to generate php-fpm config: %w", err)
	}

	// Free the pools' socket paths: php-fpm refuses to start every pool when
	// one of them is still in use. Only this master's pools are touched;
	// isolated masters' sockets in the same directory stay.
	clearSockets(poolSocketPaths(c.getPoolsDir()))

	// Start php-fpm with our custom config, allowed enough open files for
	// many pools
	raiseChildFileLimit()
	binary := c.getBinaryPath()
	configPath := c.getConfigPath()

	cmd := exec.Command(binary, "-y", configPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("failed to start php-fpm: %w\nOutput: %s", err, output)
	}

	return nil
}

// Stop stops PHP-FPM service (Note: on Linux with systemd, we don't stop the shared service)
func (c *FPMController) Stop() error {
	if c.useSystemd() {
		// On Linux, we don't stop the systemd service because it's shared
		// Just reload to unload the removed pool
		if c.IsRunning() {
			serviceName := c.getSystemdServiceName()
			cmd := exec.Command("sudo", "systemctl", "reload", serviceName)
			_ = cmd.Run() // Ignore errors, pool file is already removed
		}
		return nil
	}

	// MageBox's own master: stop it and wait until it has exited
	c.master().stop()
	return nil
}

// IsRunning checks if PHP-FPM is running for this version
func (c *FPMController) IsRunning() bool {
	if c.useSystemd() {
		// Use systemctl is-active on Linux
		serviceName := c.getSystemdServiceName()
		cmd := exec.Command("systemctl", "is-active", "--quiet", serviceName)
		return cmd.Run() == nil
	}

	// MageBox's own master: the process must be this master, not merely the
	// PID in the PID file
	_, ok := c.master().running()
	return ok
}

// EnsureServing starts or reloads PHP-FPM so it picks up the current pools,
// then checks that socketPath accepts connections. When it does not (the
// master died after the reload, ran out of open files, or another process
// took a socket), it restarts the master once and checks again. The error
// carries the end of the PHP-FPM error log.
func (c *FPMController) EnsureServing(socketPath string) error {
	var err error
	if c.IsRunning() {
		err = c.Reload()
	} else {
		err = c.Start()
	}
	if err != nil {
		return err
	}
	if waitForSocket(socketPath, fpmSocketTimeout) {
		return nil
	}

	if err := c.Restart(); err != nil {
		return err
	}
	if waitForSocket(socketPath, fpmSocketTimeout) {
		return nil
	}
	msg := fmt.Sprintf("PHP-FPM %s does not accept connections on %s", c.version, socketPath)
	if tail := tailLines(c.errorLogForMessages(), 3); tail != "" {
		msg += ":\n" + tail
	}
	return fmt.Errorf("%s", msg)
}

// errorLogForMessages returns the error log worth quoting: MageBox's own for
// its master, none for a systemd-managed master that logs elsewhere.
func (c *FPMController) errorLogForMessages() string {
	if c.useSystemd() {
		return ""
	}
	return c.getErrorLogPath()
}

// GetIncludeDirective returns the include path for all pools (deprecated - use GetIncludeDirectiveForVersion)
func (g *PoolGenerator) GetIncludeDirective() string {
	return g.basePoolsDir + "/*/*.conf"
}

// GetIncludeDirectiveForVersion returns the include path for version-specific pools
func (g *PoolGenerator) GetIncludeDirectiveForVersion(phpVersion string) string {
	return g.getVersionPoolsDir(phpVersion) + "/*.conf"
}

// SetupFPMConfig creates symlinks from PHP-FPM conf.d directories to MageBox pools
func (g *PoolGenerator) SetupFPMConfig(version string) error {
	// Determine PHP-FPM conf.d directory based on platform and version
	var fpmConfDir string
	switch g.platform.Type {
	case platform.Darwin:
		// Check Homebrew ARM first, then Intel
		armPath := fmt.Sprintf("/opt/homebrew/etc/php/%s/php-fpm.d", version)
		intelPath := fmt.Sprintf("/usr/local/etc/php/%s/php-fpm.d", version)
		if _, err := os.Stat(armPath); err == nil {
			fpmConfDir = armPath
		} else {
			fpmConfDir = intelPath
		}
	case platform.Linux:
		fpmConfDir = fmt.Sprintf("/etc/php/%s/fpm/pool.d", version)
	default:
		return fmt.Errorf("unsupported platform")
	}

	// Ensure PHP-FPM conf.d directory exists
	if _, err := os.Stat(fpmConfDir); os.IsNotExist(err) {
		return fmt.Errorf("PHP-FPM config directory not found: %s", fpmConfDir)
	}

	// Create symlink from PHP-FPM conf.d to our version-specific pools directory
	symlinkPath := filepath.Join(fpmConfDir, "magebox")
	versionPoolsDir := g.getVersionPoolsDir(version)

	// Ensure version pools directory exists
	if err := os.MkdirAll(versionPoolsDir, 0755); err != nil {
		return fmt.Errorf("failed to create version pools directory: %w", err)
	}

	// Check if symlink already exists
	if linkTarget, err := os.Readlink(symlinkPath); err == nil {
		// Symlink exists, check if it points to the right place
		if linkTarget == versionPoolsDir {
			return nil // Already configured correctly
		}
		// Remove old symlink
		cmd := exec.Command("sudo", "rm", symlinkPath)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("failed to remove old PHP-FPM symlink: %w", err)
		}
	}

	// Create symlink with sudo
	cmd := exec.Command("sudo", "ln", "-s", versionPoolsDir, symlinkPath)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("failed to create PHP-FPM symlink: %w", err)
	}

	return nil
}
