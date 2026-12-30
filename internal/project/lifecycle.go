package project

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"qoliber/magebox/internal/blackfire"
	"qoliber/magebox/internal/config"
	"qoliber/magebox/internal/database"
	"qoliber/magebox/internal/dns"
	"qoliber/magebox/internal/docker"
	"qoliber/magebox/internal/nginx"
	"qoliber/magebox/internal/php"
	"qoliber/magebox/internal/platform"
	"qoliber/magebox/internal/ssl"
	"qoliber/magebox/internal/testmode"
	"qoliber/magebox/internal/xdebug"
)

// Manager manages project lifecycle
type Manager struct {
	platform       *platform.Platform
	sslManager     *ssl.Manager
	vhostGenerator *nginx.VhostGenerator
	poolGenerator  *php.PoolGenerator
	composeGen     *docker.ComposeGenerator
	hostsManager   *dns.HostsManager
	phpDetector    *php.Detector
	dockerDaemon   *docker.Daemon
}

// NewManager creates a new project manager
func NewManager(p *platform.Platform) *Manager {
	sslMgr := ssl.NewManager(p)
	return &Manager{
		platform:       p,
		sslManager:     sslMgr,
		vhostGenerator: nginx.NewVhostGenerator(p, sslMgr),
		poolGenerator:  php.NewPoolGenerator(p),
		composeGen:     docker.NewComposeGenerator(p),
		hostsManager:   dns.NewHostsManager(p),
		phpDetector:    php.NewDetector(p),
		dockerDaemon:   docker.NewDaemon(),
	}
}

// StartResult contains the result of a start operation
type StartResult struct {
	Config           *config.Config
	ProjectPath      string
	Domains          []string
	PHPVersion       string
	Services         []ServiceStatus // What the project uses, and whether it runs
	Errors           []error
	Warnings         []string
	SystemINIInfo    string              // Instructions for system INI settings (if any)
	SystemSettings   map[string]string   // PHP_INI_SYSTEM settings that were configured
	PreviousINIOwner *php.SystemINIOwner // Previous owner if system settings were overwritten
}

// Start starts a project
func (m *Manager) Start(projectPath string) (*StartResult, error) {
	result := &StartResult{
		ProjectPath: projectPath,
		Errors:      make([]error, 0),
		Warnings:    make([]string, 0),
	}

	// Load configuration
	cfg, err := config.LoadFromPath(projectPath)
	if err != nil {
		return nil, err
	}
	result.Config = cfg
	result.PHPVersion = cfg.PHP

	// Extract domains
	for _, d := range cfg.Domains {
		result.Domains = append(result.Domains, d.Host)
	}

	// Check PHP version is installed
	if !m.phpDetector.IsVersionInstalled(cfg.PHP) {
		return nil, &PHPNotInstalledError{
			Version:  cfg.PHP,
			Platform: m.platform,
		}
	}

	// Install the PHP extension the project's database needs, before PHP-FPM
	// is started or reloaded below so it loads
	if msg, err := m.ensurePHPDatabaseExtension(projectPath, cfg); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("PHP extension: %v", err))
	} else if msg != "" {
		result.Warnings = append(result.Warnings, msg)
	}

	// Generate SSL certificates
	if err := m.generateSSLCerts(cfg); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("SSL: %v", err))
	}

	// Resolve PHP-FPM process manager settings (project overrides global default)
	pmSettings, err := m.resolvePM(cfg)
	if err != nil {
		return nil, fmt.Errorf("PHP-FPM process manager: %w", err)
	}

	fpmServing := true

	// Check if project uses isolated PHP-FPM master
	isolatedController := php.NewIsolatedFPMController(m.platform)

	if cfg.Isolated {
		// Enable isolated PHP-FPM master for this project
		settings := cfg.PHPINI
		if settings == nil {
			settings = make(map[string]string)
		}
		// Default: disable opcache for isolated development projects if not specified
		if _, hasOpcache := settings["opcache.enable"]; !hasOpcache {
			settings["opcache.enable"] = "0"
		}

		_, err := isolatedController.Enable(cfg.Name, projectPath, cfg.PHP, settings, &pmSettings)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("isolated PHP-FPM: %w", err))
			fpmServing = false
		}
		result.Warnings = append(result.Warnings, "Using isolated PHP-FPM master")
	} else {
		// Disable isolation if it was previously enabled but config changed
		if isolatedController.IsIsolated(cfg.Name) {
			if err := isolatedController.Disable(cfg.Name); err != nil {
				result.Warnings = append(result.Warnings, fmt.Sprintf("Failed to disable isolation: %v", err))
			}
		}

		// Generate PHP-FPM pool (Mailpit always enabled for local dev safety)
		// This prevents accidental emails to real addresses during development
		poolResult, err := m.poolGenerator.GenerateWithResult(cfg.Name, projectPath, cfg.PHP, cfg.Env, cfg.PHPINI, true, &pmSettings)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("PHP-FPM pool: %w", err))
		} else if poolResult != nil {
			// Track system INI settings info
			result.SystemSettings = poolResult.SystemSettings
			result.PreviousINIOwner = poolResult.PreviousOwner

			// Generate activation instructions if there are system settings
			if len(poolResult.SystemSettings) > 0 {
				sysMgr := m.poolGenerator.GetSystemINIManager()
				result.SystemINIInfo = sysMgr.FormatActivationInstructions(cfg.PHP, poolResult.SystemSettings)

				// Add warning if settings were taken over from another project
				if poolResult.PreviousOwner != nil {
					result.Warnings = append(result.Warnings,
						fmt.Sprintf("PHP system settings taken over from project '%s'", poolResult.PreviousOwner.ProjectName))
				}
			}
		}

		// Start or reload shared PHP-FPM to pick up the new pool, and check
		// that the project's socket answers, restarting the master if not
		fpmController := php.NewFPMController(m.platform, cfg.PHP)
		if err := fpmController.EnsureServing(m.poolGenerator.GetSocketPath(cfg.Name, cfg.PHP)); err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("PHP-FPM: %w", err))
			fpmServing = false
		}
	}

	// Generate Nginx vhost
	if err := m.vhostGenerator.Generate(cfg, projectPath); err != nil {
		result.Errors = append(result.Errors, fmt.Errorf("nginx vhost: %w", err))
	}

	// The host to store map is shared by every project, so it is rebuilt from
	// all of them: nginx accepts only one map per variable.
	if err := m.vhostGenerator.EnsureStoreMap(m.collectAllProjectConfigs(cfg)); err != nil {
		result.Errors = append(result.Errors, fmt.Errorf("store map: %w", err))
	}

	result.Warnings = append(result.Warnings, cfg.DeprecationWarnings...)

	// Reload Nginx to pick up new vhost
	nginxController := nginx.NewController(m.platform)
	if err := nginxController.Reload(); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("Nginx reload: %v", err))
	}

	// Add domains to /etc/hosts only if using hosts mode (not dnsmasq)
	// Skip in test mode
	if !testmode.SkipDNS() {
		globalCfg, err := config.LoadGlobalConfig(m.platform.HomeDir)
		if err == nil && globalCfg.UseHosts() {
			if err := m.hostsManager.AddDomains(result.Domains); err != nil {
				result.Warnings = append(result.Warnings, fmt.Sprintf("DNS: %v", err))
			}
		}
	}

	dockerServices := m.startDocker(cfg, result)

	// Generate/update Magento env.php if it's a Magento project
	if err := m.ensureEnvPHP(projectPath, cfg); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("env.php: %v", err))
	}

	result.Services = append([]ServiceStatus{
		{Name: fmt.Sprintf("PHP-FPM %s", cfg.PHP), IsRunning: fpmServing},
		{Name: "Nginx", IsRunning: nginxController.IsRunning()},
	}, dockerServices...)

	return result, nil
}

// Stop stops a project
func (m *Manager) Stop(projectPath string) error {
	cfg, err := config.LoadFromPath(projectPath)
	if err != nil {
		return err
	}

	// Remove Nginx vhost
	if err := m.vhostGenerator.Remove(cfg.Name); err != nil {
		return fmt.Errorf("failed to remove nginx vhost: %w", err)
	}

	// Reload Nginx
	nginxController := nginx.NewController(m.platform)
	_ = nginxController.Reload()

	// Stop isolated PHP-FPM master if project uses isolation
	isolatedController := php.NewIsolatedFPMController(m.platform)
	if isolatedController.IsIsolated(cfg.Name) {
		_ = isolatedController.Stop(cfg.Name)
	}

	// Remove PHP-FPM pool (for non-isolated projects)
	if err := m.poolGenerator.Remove(cfg.Name); err != nil {
		// Non-fatal for isolated projects (they don't have shared pools)
		if !cfg.Isolated {
			return fmt.Errorf("failed to remove php-fpm pool: %w", err)
		}
	}

	// Reload PHP-FPM to unload the pool (only for shared FPM)
	if !cfg.Isolated {
		fpmController := php.NewFPMController(m.platform, cfg.PHP)
		_ = fpmController.Reload()
	}

	// Remove domains from /etc/hosts only if using hosts mode (not dnsmasq)
	// Skip in test mode
	if !testmode.SkipDNS() {
		globalCfg, err := config.LoadGlobalConfig(m.platform.HomeDir)
		if err == nil && globalCfg.UseHosts() {
			domains := make([]string, 0, len(cfg.Domains))
			for _, d := range cfg.Domains {
				domains = append(domains, d.Host)
			}
			if err := m.hostsManager.RemoveDomains(domains); err != nil {
				return fmt.Errorf("failed to remove dns entries: %w", err)
			}
		}
	}

	return nil
}

// Status returns the status of a project
func (m *Manager) Status(projectPath string) (*ProjectStatus, error) {
	cfg, err := config.LoadFromPath(projectPath)
	if err != nil {
		return nil, err
	}

	status := &ProjectStatus{
		Name:       cfg.Name,
		Path:       projectPath,
		PHPVersion: cfg.PHP,
		Domains:    make([]string, 0, len(cfg.Domains)),
		Services:   make(map[string]ServiceStatus),
	}

	for _, d := range cfg.Domains {
		status.Domains = append(status.Domains, d.Host)
	}

	// Check PHP-FPM
	fpmController := php.NewFPMController(m.platform, cfg.PHP)
	status.Services["php-fpm"] = ServiceStatus{
		Name:      fmt.Sprintf("PHP-FPM %s", cfg.PHP),
		IsRunning: fpmController.IsRunning(),
	}

	// Check Nginx
	nginxController := nginx.NewController(m.platform)
	status.Services["nginx"] = ServiceStatus{
		Name:      "Nginx",
		IsRunning: nginxController.IsRunning(),
	}

	// Check Docker services (skip actual check in test mode)
	if !testmode.SkipDocker() {
		dockerController := docker.NewDockerController(m.composeGen.ComposeFilePath())
		if db, _ := cfg.Services.Database(); db != nil {
			status.Services[db.Engine.Name()] = ServiceStatus{
				Name:      db.Label(),
				IsRunning: dockerController.IsServiceRunning(db.ServiceName()),
			}
		}
		if cfg.Services.HasCacheService() {
			svcName := cfg.Services.GetCacheServiceName()
			status.Services[svcName] = ServiceStatus{
				Name:      cfg.Services.GetCacheServiceDisplayName(),
				IsRunning: dockerController.IsServiceRunning(svcName),
			}
		}
		if cfg.Services.HasOpenSearch() {
			// A single shared OpenSearch container serves all projects.
			status.Services["opensearch"] = ServiceStatus{
				Name:      fmt.Sprintf("OpenSearch %s", cfg.Services.OpenSearch.Version),
				IsRunning: dockerController.IsServiceRunning("opensearch"),
			}
		}
		if cfg.Services.HasElasticsearch() {
			// A single shared Elasticsearch container serves all projects.
			status.Services["elasticsearch"] = ServiceStatus{
				Name:      fmt.Sprintf("Elasticsearch %s", cfg.Services.Elasticsearch.Version),
				IsRunning: dockerController.IsServiceRunning("elasticsearch"),
			}
		}
	} else {
		// In test mode, report Docker services as "test mode"
		if db, _ := cfg.Services.Database(); db != nil {
			status.Services[db.Engine.Name()] = ServiceStatus{
				Name:      db.Label() + " (test mode)",
				IsRunning: false,
			}
		}
		if cfg.Services.HasCacheService() {
			svcName := cfg.Services.GetCacheServiceName()
			status.Services[svcName] = ServiceStatus{
				Name:      cfg.Services.GetCacheServiceDisplayName() + " (test mode)",
				IsRunning: false,
			}
		}
		if cfg.Services.HasOpenSearch() {
			status.Services["opensearch"] = ServiceStatus{
				Name:      fmt.Sprintf("OpenSearch %s (test mode)", cfg.Services.OpenSearch.Version),
				IsRunning: false,
			}
		}
		if cfg.Services.HasElasticsearch() {
			status.Services["elasticsearch"] = ServiceStatus{
				Name:      fmt.Sprintf("Elasticsearch %s (test mode)", cfg.Services.Elasticsearch.Version),
				IsRunning: false,
			}
		}
	}

	// Check Xdebug status
	xdebugMgr := xdebug.NewManager(m.platform)
	xdebugEnabled := xdebugMgr.IsEnabled(cfg.PHP)
	status.Services["xdebug"] = ServiceStatus{
		Name:      "Xdebug",
		IsRunning: xdebugEnabled,
	}

	// Check Blackfire status
	blackfireMgr := blackfire.NewManager(m.platform, nil)
	blackfireEnabled := blackfireMgr.IsExtensionEnabled(cfg.PHP)
	status.Services["blackfire"] = ServiceStatus{
		Name:      "Blackfire",
		IsRunning: blackfireEnabled,
	}

	// Populate config paths
	status.ConfigPaths = ConfigPaths{
		ProjectConfig: filepath.Join(projectPath, config.ConfigFileName),
		PHPFPMPool:    filepath.Join(m.platform.MageBoxDir(), "php", "pools", cfg.PHP, cfg.Name+".conf"),
	}

	// Find nginx vhosts for this project
	vhostsPattern := filepath.Join(m.platform.MageBoxDir(), "nginx", "vhosts", cfg.Name+"-*.conf")
	if vhosts, err := filepath.Glob(vhostsPattern); err == nil {
		status.ConfigPaths.NginxVhosts = vhosts
	}

	return status, nil
}

// generateSSLCerts generates SSL certificates for all domains. Hosts are grouped
// by base domain so a single wildcard certificate covers a project's subdomains,
// while each exact host is also added as a SAN — a wildcard only matches one
// label, so a nested host like "shop.nl.b2b-case.localhost" would otherwise not
// be covered by "*.b2b-case.localhost".
func (m *Manager) generateSSLCerts(cfg *config.Config) error {
	hostsByBase := make(map[string][]string)
	var bases []string
	for _, domain := range cfg.Domains {
		if !domain.IsSSLEnabled() {
			continue
		}
		base := ssl.ExtractBaseDomain(domain.Host)
		if _, seen := hostsByBase[base]; !seen {
			bases = append(bases, base)
		}
		hostsByBase[base] = append(hostsByBase[base], domain.Host)
	}

	for _, base := range bases {
		if _, err := m.sslManager.EnsureCert(base, hostsByBase[base]...); err != nil {
			return err
		}
	}
	return nil
}

// startDocker brings up the project's Docker services, starting Docker itself
// when it is not running, and returns which of them run. Problems are added to
// the result.
func (m *Manager) startDocker(cfg *config.Config, result *StartResult) []ServiceStatus {
	if testmode.SkipDocker() {
		statuses := dockerServiceStatuses(cfg, nil)
		for i := range statuses {
			statuses[i].Name += " (test mode)"
		}
		return statuses
	}

	// Without a daemon every later step fails too; report only the cause
	if err := m.dockerDaemon.Ensure(); err != nil {
		result.Errors = append(result.Errors, err)
		return dockerServiceStatuses(cfg, nil)
	}

	upErr := m.startDockerServices(cfg)
	if upErr != nil {
		result.Errors = append(result.Errors, fmt.Errorf("docker: %w", upErr))
	}

	// Create database if needed
	if err := m.ensureDatabase(cfg); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("Database: %v", err))
	}

	// Flush Redis cache on start (clean slate)
	if cfg.Services.HasRedis() {
		if err := m.flushRedis(); err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("Redis flush: %v", err))
		}
	}

	running, err := docker.NewDockerController(m.composeGen.ComposeFilePath()).GetRunningServices()
	if err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("Docker service status: %v", err))
	}
	statuses := dockerServiceStatuses(cfg, running)
	if upErr == nil && err == nil {
		for _, svc := range statuses {
			if !svc.IsRunning {
				result.Errors = append(result.Errors, fmt.Errorf("%s stopped right after it was started", svc.Name))
			}
		}
	}
	return statuses
}

// startDockerServices starts Docker services needed by the project
func (m *Manager) startDockerServices(cfg *config.Config) error {
	// Skip in test mode
	if testmode.SkipDocker() {
		return nil
	}

	// Collect configs from ALL projects to avoid overwriting other projects' services
	allConfigs := m.collectAllProjectConfigs(cfg)

	// Generate compose file with all projects' requirements
	if err := m.composeGen.GenerateGlobalServices(allConfigs); err != nil {
		return err
	}

	// Start only the services this project needs, so the output matches the
	// Services summary instead of also touching containers owned by other
	// projects in the shared compose file.
	dockerController := docker.NewDockerController(m.composeGen.ComposeFilePath())
	var names []string
	for _, svc := range projectComposeServices(cfg) {
		names = append(names, svc.name)
	}
	return dockerController.UpServices(names)
}

// composeService is a Docker service a project uses.
type composeService struct {
	name  string // service name in the global compose file
	label string // name shown to the user
}

// projectComposeServices returns the Docker services that belong to this
// project, with names matching the global compose file.
func projectComposeServices(cfg *config.Config) []composeService {
	var services []composeService
	if db, _ := cfg.Services.Database(); db != nil {
		services = append(services, composeService{db.ServiceName(), db.Label()})
	}
	if cfg.Services.HasCacheService() {
		services = append(services, composeService{cfg.Services.GetCacheServiceName(), cfg.Services.GetCacheServiceDisplayName()})
	}
	if cfg.Services.HasOpenSearch() {
		services = append(services, composeService{"opensearch", fmt.Sprintf("OpenSearch %s", cfg.Services.OpenSearch.Version)})
	}
	if cfg.Services.HasElasticsearch() {
		services = append(services, composeService{"elasticsearch", fmt.Sprintf("Elasticsearch %s", cfg.Services.Elasticsearch.Version)})
	}
	if cfg.Services.HasRabbitMQ() {
		services = append(services, composeService{"rabbitmq", "RabbitMQ"})
	}
	if cfg.Services.HasVarnish() {
		services = append(services, composeService{"varnish", "Varnish"})
	}
	// Mailpit is always started for local-dev safety
	return append(services, composeService{"mailpit", "Mailpit"})
}

// collectAllProjectConfigs gathers configs from all registered projects
// ensuring the current project's config is included
func (m *Manager) collectAllProjectConfigs(currentCfg *config.Config) []*config.Config {
	configs := []*config.Config{currentCfg}
	seen := make(map[string]bool)
	if currentCfg != nil {
		seen[currentCfg.Name] = true
	}

	// Discover all projects
	discovery := NewProjectDiscovery(m.platform)
	projects, err := discovery.DiscoverProjects()
	if err != nil {
		// On error, just use current config
		return configs
	}

	// Load config from each project
	for _, proj := range projects {
		if !proj.HasConfig || seen[proj.Name] {
			continue
		}
		projCfg, err := config.LoadFromPath(proj.Path)
		if err != nil {
			continue
		}
		configs = append(configs, projCfg)
		seen[proj.Name] = true
	}

	return configs
}

// databaseReadyTimeout bounds the wait for a database server on start. A first
// start of MySQL initializes its data directory, which can take a minute.
const databaseReadyTimeout = 2 * time.Minute

// phpDatabaseExtension names a PHP extension a project's database needs: the
// PDO driver PHP loads, the reason it is needed and the extension to install.
type phpDatabaseExtension struct {
	module  string // as listed by php -m, e.g. pdo_pgsql
	reason  string // what needs it, for messages
	install string // name for php.ExtensionManager, e.g. pgsql
}

// requiredDatabaseExtension returns the PDO driver the project's database
// needs, or nil when PHP needs nothing extra. PostgreSQL needs pdo_pgsql. A
// Laravel project whose .env sets DB_CONNECTION=sqlite needs pdo_sqlite, which
// some distributions package apart from PHP itself. MySQL and MariaDB need
// pdo_mysql, which MageBox installs with PHP.
func requiredDatabaseExtension(projectPath string, cfg *config.Config) *phpDatabaseExtension {
	if db, err := cfg.Services.Database(); err == nil && db != nil && db.Engine.Family() == database.PostgresFamily {
		return &phpDatabaseExtension{module: "pdo_pgsql", reason: "PostgreSQL", install: "pgsql"}
	}
	if cfg.GetType() == config.ProjectTypeLaravel && envValue(filepath.Join(projectPath, ".env"), "DB_CONNECTION") == "sqlite" {
		return &phpDatabaseExtension{module: "pdo_sqlite", reason: "SQLite (DB_CONNECTION=sqlite in .env)", install: "sqlite3"}
	}
	return nil
}

// envValue returns the value of key in a dotenv file, unquoted, or "" when
// the file or the key is missing.
func envValue(path, key string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	value := ""
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "export "))
		name, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(name) != key {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		} else if i := strings.Index(v, " #"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		value = v // the last assignment wins, as in Laravel
	}
	return value
}

// ensurePHPDatabaseExtension installs the PDO driver the project's database
// needs (see requiredDatabaseExtension) for its PHP version when it is
// missing. It returns a message for the user, and the install command when
// the driver cannot be installed now.
func (m *Manager) ensurePHPDatabaseExtension(projectPath string, cfg *config.Config) (string, error) {
	ext := requiredDatabaseExtension(projectPath, cfg)
	if ext == nil {
		return "", nil
	}
	phpBin := m.platform.PHPBinary(cfg.PHP)
	if php.HasExtension(phpBin, ext.module) {
		return "", nil
	}

	mgr := php.NewExtensionManager(m.platform)
	installCmd := mgr.InstallCommand(ext.install, cfg.PHP)
	if !platform.CanRunSudo() {
		return fmt.Sprintf("PHP %s lacks %s, which %s needs. Install it with: %s", cfg.PHP, ext.module, ext.reason, installCmd), nil
	}
	if errs := mgr.Install([]string{ext.install}, cfg.PHP); len(errs) > 0 {
		return "", fmt.Errorf("installing %s for PHP %s failed (%v), install it with: %s", ext.module, cfg.PHP, errs[0], installCmd)
	}
	if !php.HasExtension(phpBin, ext.module) {
		return "", fmt.Errorf("PHP %s still lacks %s, install it with: %s", cfg.PHP, ext.module, installCmd)
	}
	return fmt.Sprintf("Installed %s for PHP %s", ext.module, cfg.PHP), nil
}

// ensureDatabase creates the database if it doesn't exist
func (m *Manager) ensureDatabase(cfg *config.Config) error {
	// Skip in test mode
	if testmode.SkipDocker() {
		return nil
	}

	db, err := cfg.Services.Database()
	if err != nil || db == nil {
		return err
	}

	dockerController := docker.NewDockerController(m.composeGen.ComposeFilePath())
	if !dockerController.IsServiceRunning(db.ServiceName()) {
		return fmt.Errorf("database service %s is not running", db.ServiceName())
	}
	if err := db.WaitReady(databaseReadyTimeout); err != nil {
		return err
	}

	// Create database (use sanitized name - hyphens replaced with underscores)
	_, err = db.CreateDatabase(cfg.DatabaseName())
	return err
}

// dockerServiceStatuses reports for each Docker service of the project whether
// its container is in the given list of running compose services.
func dockerServiceStatuses(cfg *config.Config, running []string) []ServiceStatus {
	var statuses []ServiceStatus
	for _, svc := range projectComposeServices(cfg) {
		statuses = append(statuses, ServiceStatus{
			Name:      svc.label,
			IsRunning: slices.Contains(running, svc.name),
		})
	}
	return statuses
}

// ConfigPaths contains paths to generated configuration files
type ConfigPaths struct {
	ProjectConfig string   // .magebox.yaml
	PHPFPMPool    string   // ~/.magebox/php/pools/{version}/{project}.conf
	NginxVhosts   []string // ~/.magebox/nginx/vhosts/{project}-*.conf
}

// ProjectStatus represents the status of a project
type ProjectStatus struct {
	Name        string
	Path        string
	PHPVersion  string
	Domains     []string
	Services    map[string]ServiceStatus
	ConfigPaths ConfigPaths
}

// ServiceStatus represents the status of a service
type ServiceStatus struct {
	Name      string
	IsRunning bool
	Port      int
}

// PHPNotInstalledError indicates PHP is not installed
type PHPNotInstalledError struct {
	Version  string
	Platform *platform.Platform
}

func (e *PHPNotInstalledError) Error() string {
	return php.FormatNotInstalledMessage(e.Version, e.Platform)
}

// Init initializes a new .magebox.yaml file in the given directory
func (m *Manager) Init(projectPath string, projectName string, projectType string, phpVersion string) error {
	configPath := filepath.Join(projectPath, config.ConfigFileName)

	if !config.ValidProjectType(projectType) {
		return fmt.Errorf("unknown project type %q, expected one of: %s", projectType, strings.Join(config.ProjectTypes, ", "))
	}

	// Check if file already exists
	if _, err := os.Stat(configPath); err == nil {
		return fmt.Errorf("%s file already exists", config.ConfigFileName)
	}

	// Get configured defaults from global config
	homeDir, _ := os.UserHomeDir()
	globalCfg, _ := config.LoadGlobalConfig(homeDir)
	tld := globalCfg.GetTLD()
	defaults := globalCfg.DefaultServices

	// Derive domain from project name
	domain := projectName + "." + tld

	// Build services block from global defaults
	var services strings.Builder
	services.WriteString("services:\n")
	// One database engine: PostgreSQL for a Laravel project when it is the
	// configured default, otherwise MySQL, otherwise MariaDB.
	switch {
	case projectType == config.ProjectTypeLaravel && defaults.Postgres != "":
		services.WriteString(fmt.Sprintf("  postgres: \"%s\"\n", defaults.Postgres))
	case defaults.MySQL != "":
		services.WriteString(fmt.Sprintf("  mysql: \"%s\"\n", defaults.MySQL))
	case defaults.MariaDB != "":
		services.WriteString(fmt.Sprintf("  mariadb: \"%s\"\n", defaults.MariaDB))
	}
	if defaults.Valkey {
		services.WriteString("  valkey: true\n")
	} else if defaults.Redis {
		services.WriteString("  redis: true\n")
	}
	// WordPress has no use for a search engine or message queue out of the
	// box, and the global defaults are chosen with Magento in mind.
	if defaults.OpenSearch != "" && projectType != config.ProjectTypeWordPress {
		services.WriteString(fmt.Sprintf("  opensearch: \"%s\"\n", defaults.OpenSearch))
	}
	if defaults.RabbitMQ && projectType != config.ProjectTypeWordPress {
		services.WriteString("  rabbitmq: true\n")
	}
	if defaults.Mailpit {
		services.WriteString("  mailpit: true\n")
	}

	// Magento is the default type and is left out of the file.
	typeLine := ""
	if projectType != "" && projectType != config.ProjectTypeMagento {
		typeLine = "type: " + projectType + "\n"
	}
	content := fmt.Sprintf(`name: %s
%sdomains:
  - host: %s
php: "%s"
%s`, projectName, typeLine, domain, phpVersion, services.String())

	return os.WriteFile(configPath, []byte(content), 0644)
}

// resolvePM combines the machine-wide default process manager settings with
// the project's own `pm` block. A missing or unreadable global config is not
// fatal: the project config alone still resolves against the built-in defaults.
func (m *Manager) resolvePM(cfg *config.Config) (config.ResolvedPM, error) {
	var globalPM *config.PMConfig
	if globalCfg, err := config.LoadGlobalConfig(m.platform.HomeDir); err == nil && globalCfg != nil {
		globalPM = globalCfg.DefaultPM
	}
	return config.ResolvePM(globalPM, cfg.PM)
}

// RegenerateConfigs regenerates PHP-FPM pool and Nginx vhost configs
// without restarting services (useful for applying config changes)
func (m *Manager) RegenerateConfigs(projectPath string) error {
	cfg, err := config.LoadFromPath(projectPath)
	if err != nil {
		return err
	}

	pmSettings, err := m.resolvePM(cfg)
	if err != nil {
		return fmt.Errorf("PHP-FPM process manager: %w", err)
	}

	// Regenerate PHP-FPM pool
	if err := m.poolGenerator.Generate(cfg.Name, projectPath, cfg.PHP, cfg.Env, cfg.PHPINI, true, &pmSettings); err != nil {
		return fmt.Errorf("failed to regenerate PHP-FPM pool: %w", err)
	}

	// Regenerate Nginx vhost
	if err := m.vhostGenerator.Generate(cfg, projectPath); err != nil {
		return fmt.Errorf("failed to regenerate nginx vhost: %w", err)
	}

	return nil
}

// ValidateConfig validates a project configuration
func (m *Manager) ValidateConfig(projectPath string) (*config.Config, []string, error) {
	cfg, err := config.LoadFromPath(projectPath)
	if err != nil {
		return nil, nil, err
	}

	warnings := make([]string, 0)

	// Check if PHP version is installed
	if !m.phpDetector.IsVersionInstalled(cfg.PHP) {
		warnings = append(warnings, fmt.Sprintf("PHP %s is not installed", cfg.PHP))
	}

	// Check if mkcert is installed for SSL
	for _, domain := range cfg.Domains {
		if domain.IsSSLEnabled() && !m.sslManager.IsMkcertInstalled() {
			warnings = append(warnings, "mkcert is not installed, SSL certificates cannot be generated")
			break
		}
	}

	return cfg, warnings, nil
}

// flushRedis flushes all Redis/Valkey databases
func (m *Manager) flushRedis() error {
	// Skip in test mode
	if testmode.SkipDocker() {
		return nil
	}

	composeFile := m.composeGen.ComposeFilePath()
	dockerController := docker.NewDockerController(composeFile)

	// Try Valkey first, then Redis
	if dockerController.IsServiceRunning("valkey") {
		return dockerController.ExecSilent("valkey", "valkey-cli", "FLUSHALL")
	}
	if dockerController.IsServiceRunning("redis") {
		return dockerController.ExecSilent("redis", "redis-cli", "FLUSHALL")
	}

	return nil // No cache service running, nothing to flush
}

// ensureEnvPHP generates or updates Magento's app/etc/env.php
func (m *Manager) ensureEnvPHP(projectPath string, cfg *config.Config) error {
	// Check if this is a Magento project (has app/etc directory)
	appEtcDir := filepath.Join(projectPath, "app", "etc")
	if _, err := os.Stat(appEtcDir); os.IsNotExist(err) {
		return nil // Not a Magento project, skip
	}

	// Check if env.php already exists - don't overwrite existing config
	envPath := filepath.Join(appEtcDir, "env.php")
	if _, err := os.Stat(envPath); err == nil {
		// env.php exists, don't overwrite (user may have customizations)
		return nil
	}

	// Generate new env.php
	envGen := newEnvGenerator(projectPath, cfg)
	return envGen.Generate()
}

// RegenerateEnvPHP overwrites Magento's app/etc/env.php with the MageBox template,
// applying settings like developer mode and service configuration.
func (m *Manager) RegenerateEnvPHP(projectPath string) error {
	cfg, err := config.LoadFromPath(projectPath)
	if err != nil {
		return err
	}

	envGen := newEnvGenerator(projectPath, cfg)
	return envGen.Generate()
}
