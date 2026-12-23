package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"qoliber/magebox/internal/database"
)

// Project types
const (
	ProjectTypeMagento   = "magento"
	ProjectTypeLaravel   = "laravel"
	ProjectTypeWordPress = "wordpress"
)

// ProjectTypes lists every supported project type, in the order help texts
// and error messages show them.
var ProjectTypes = []string{ProjectTypeMagento, ProjectTypeLaravel, ProjectTypeWordPress}

// ValidProjectType reports whether t is a supported project type. An empty
// value is valid and means "magento".
func ValidProjectType(t string) bool {
	if t == "" {
		return true
	}
	for _, known := range ProjectTypes {
		if t == known {
			return true
		}
	}
	return false
}

// defaultRootForType returns the document root a project type uses when no
// root is configured and none can be discovered.
func defaultRootForType(projectType string) string {
	switch projectType {
	case ProjectTypeLaravel:
		return "public"
	case ProjectTypeWordPress:
		return "."
	default:
		return "pub"
	}
}

// Config represents the merged configuration from .magebox and .magebox.local
type Config struct {
	Name          string             `yaml:"name"`
	Type          string             `yaml:"type,omitempty"` // Project type: "magento" (default), "laravel" or "wordpress"
	Domains       []Domain           `yaml:"domains"`
	PHP           string             `yaml:"php"`
	PHPINI        map[string]string  `yaml:"php_ini,omitempty"`
	PM            *PMConfig          `yaml:"pm,omitempty"`       // PHP-FPM process manager tuning
	Isolated      bool               `yaml:"isolated,omitempty"` // Use dedicated PHP-FPM master for this project
	Services      Services           `yaml:"services"`
	Env           map[string]string  `yaml:"env,omitempty"`
	Commands      map[string]Command `yaml:"commands,omitempty"`
	Testing       *TestingConfig     `yaml:"testing,omitempty"`
	ComposeFile   string             `yaml:"compose_file,omitempty"` // Path to project-specific docker-compose.yml
	Sandbox       *SandboxConfig     `yaml:"sandbox,omitempty"`
	IncludeConfig []string           `yaml:"include_config,omitempty"` // Paths to additional config files or directories to merge

	// DeprecationWarnings are filled by the loader for settings that still work
	// under an old name. Not part of the file itself.
	DeprecationWarnings []string `yaml:"-"`
}

// GetType returns the project type, defaulting to "magento"
func (c *Config) GetType() string {
	if c.Type == "" {
		return ProjectTypeMagento
	}
	return c.Type
}

// IsMagento returns true if this is a Magento project
func (c *Config) IsMagento() bool {
	return c.GetType() == ProjectTypeMagento
}

// IsLaravel returns true if this is a Laravel project
func (c *Config) IsLaravel() bool {
	return c.GetType() == ProjectTypeLaravel
}

// IsWordPress returns true if this is a WordPress project
func (c *Config) IsWordPress() bool {
	return c.GetType() == ProjectTypeWordPress
}

// GetDefaultRoot returns the default document root for this project type
func (c *Config) GetDefaultRoot() string {
	return defaultRootForType(c.GetType())
}

// TestingConfig represents the testing configuration
type TestingConfig struct {
	PHPUnit     *PHPUnitTestConfig     `yaml:"phpunit,omitempty"`
	Integration *IntegrationTestConfig `yaml:"integration,omitempty"`
	PHPStan     *PHPStanTestConfig     `yaml:"phpstan,omitempty"`
	PHPCS       *PHPCSTestConfig       `yaml:"phpcs,omitempty"`
	PHPMD       *PHPMDTestConfig       `yaml:"phpmd,omitempty"`
}

// PHPUnitTestConfig represents PHPUnit configuration
type PHPUnitTestConfig struct {
	Enabled   bool   `yaml:"enabled,omitempty"`
	Config    string `yaml:"config,omitempty"`
	TestSuite string `yaml:"testsuite,omitempty"`
}

// IntegrationTestConfig represents Magento integration test configuration
type IntegrationTestConfig struct {
	Enabled   bool   `yaml:"enabled,omitempty"`
	Config    string `yaml:"config,omitempty"`
	DBHost    string `yaml:"db_host,omitempty"`
	DBPort    int    `yaml:"db_port,omitempty"`
	DBName    string `yaml:"db_name,omitempty"`
	DBUser    string `yaml:"db_user,omitempty"`
	DBPass    string `yaml:"db_pass,omitempty"`
	Tmpfs     bool   `yaml:"tmpfs,omitempty"`      // Run MySQL in RAM for faster tests
	TmpfsSize string `yaml:"tmpfs_size,omitempty"` // RAM size (default: 1g)
	KeepAlive bool   `yaml:"keep_alive,omitempty"` // Keep container running after tests
}

// PHPStanTestConfig represents PHPStan configuration
type PHPStanTestConfig struct {
	Enabled bool     `yaml:"enabled,omitempty"`
	Level   int      `yaml:"level,omitempty"`
	Config  string   `yaml:"config,omitempty"`
	Paths   []string `yaml:"paths,omitempty"`
}

// PHPCSTestConfig represents PHP_CodeSniffer configuration
type PHPCSTestConfig struct {
	Enabled  bool     `yaml:"enabled,omitempty"`
	Standard string   `yaml:"standard,omitempty"`
	Config   string   `yaml:"config,omitempty"`
	Paths    []string `yaml:"paths,omitempty"`
}

// PHPMDTestConfig represents PHP Mess Detector configuration
type PHPMDTestConfig struct {
	Enabled bool     `yaml:"enabled,omitempty"`
	Ruleset string   `yaml:"ruleset,omitempty"`
	Config  string   `yaml:"config,omitempty"`
	Paths   []string `yaml:"paths,omitempty"`
}

// SandboxConfig configures the bubblewrap sandbox for AI coding agents
type SandboxConfig struct {
	// DefaultTool is the default command to run (default: "claude")
	DefaultTool string `yaml:"default_tool,omitempty"`
	// ExtraROBinds are additional read-only bind mounts
	ExtraROBinds []string `yaml:"extra_ro_binds,omitempty"`
	// ExtraBinds are additional read-write bind mounts
	ExtraBinds []string `yaml:"extra_binds,omitempty"`
	// ToolProfiles overrides for known tool configs
	ToolProfiles map[string]SandboxToolProfile `yaml:"tool_profiles,omitempty"`
}

// SandboxToolProfile defines sandbox config for a specific AI tool
type SandboxToolProfile struct {
	// Command is the binary name or path to execute
	Command string `yaml:"command,omitempty"`
	// Args are default arguments for this tool
	Args []string `yaml:"args,omitempty"`
	// ConfigDirs are directories to bind read-write (e.g., ~/.claude)
	ConfigDirs []string `yaml:"config_dirs,omitempty"`
	// ConfigFiles are individual files to bind read-write
	ConfigFiles []string `yaml:"config_files,omitempty"`
}

// Command represents a custom command that can be run via "magebox run <name>"
type Command struct {
	Description string `yaml:"description,omitempty"`
	Run         string `yaml:"run"`
}

// UnmarshalYAML allows commands to be defined as string or object
func (c *Command) UnmarshalYAML(unmarshal func(interface{}) error) error {
	// First try as string
	var raw interface{}
	if err := unmarshal(&raw); err != nil {
		return err
	}

	switch v := raw.(type) {
	case string:
		// commands:
		//   deploy: "php bin/magento deploy:mode:set production"
		c.Run = v
		return nil
	case map[string]interface{}:
		// commands:
		//   deploy:
		//     description: "Deploy to production mode"
		//     run: "php bin/magento deploy:mode:set production"
		if run, ok := v["run"].(string); ok {
			c.Run = run
		}
		if desc, ok := v["description"].(string); ok {
			c.Description = desc
		}
		return nil
	default:
		return nil
	}
}

// Domain represents a domain configuration
type Domain struct {
	Host      string `yaml:"host"`
	Root      string `yaml:"root,omitempty"`
	SSL       *bool  `yaml:"ssl,omitempty"`
	StoreCode string `yaml:"store_code,omitempty"` // Magento store/website code for multi-store setup
	StoreType string `yaml:"store_type,omitempty"` // "store" or "website" (default: "store")

	// MageRunCode and MageRunType are the names these settings had before 2.2.0.
	// They are still read, because the loader ignores unknown keys and a project
	// written for an older release would otherwise lose its store code without
	// any warning and serve the wrong store.
	MageRunCode string `yaml:"mage_run_code,omitempty"`
	MageRunType string `yaml:"mage_run_type,omitempty"`
}

// Services represents the services configuration
type Services struct {
	MySQL         *ServiceConfig `yaml:"mysql,omitempty"`
	MariaDB       *ServiceConfig `yaml:"mariadb,omitempty"`
	Postgres      *ServiceConfig `yaml:"postgres,omitempty"`
	Redis         *ServiceConfig `yaml:"redis,omitempty"`
	Valkey        *ServiceConfig `yaml:"valkey,omitempty"`
	OpenSearch    *ServiceConfig `yaml:"opensearch,omitempty"`
	Elasticsearch *ServiceConfig `yaml:"elasticsearch,omitempty"`
	RabbitMQ      *ServiceConfig `yaml:"rabbitmq,omitempty"`
	Mailpit       *ServiceConfig `yaml:"mailpit,omitempty"`
	Varnish       *ServiceConfig `yaml:"varnish,omitempty"`
	PhpMyAdmin    *ServiceConfig `yaml:"phpmyadmin,omitempty"`
}

// ServiceConfig represents a service configuration
// Can be specified as just a version string "8.0" or as an object with more options
type ServiceConfig struct {
	Enabled bool   `yaml:"-"`
	Version string `yaml:"version,omitempty"`
	Port    int    `yaml:"port,omitempty"`
	Memory  string `yaml:"memory,omitempty"` // RAM allocation (e.g., "2g", "1024m")
}

// UnmarshalYAML implements custom unmarshaling to handle both string and object formats
func (s *ServiceConfig) UnmarshalYAML(unmarshal func(interface{}) error) error {
	// First unmarshal to interface{} to check the type
	var raw interface{}
	if err := unmarshal(&raw); err != nil {
		return err
	}

	switch v := raw.(type) {
	case bool:
		// redis: true or redis: false
		s.Enabled = v
		return nil
	case string:
		// mysql: "8.0"
		s.Enabled = true
		s.Version = v
		return nil
	case map[string]interface{}:
		// mysql:
		//   version: "8.0"
		//   port: 3307
		//   memory: "2g"
		s.Enabled = true
		if version, ok := v["version"].(string); ok {
			s.Version = version
		}
		if port, ok := v["port"].(int); ok {
			s.Port = port
		}
		if memory, ok := v["memory"].(string); ok {
			s.Memory = memory
		}
		return nil
	default:
		s.Enabled = true
		return nil
	}
}

// MarshalYAML implements custom marshaling to preserve the original format.
// - If only Enabled is set (no version/port/memory), marshals as `true`
// - If only version is set, marshals as the version string `"8.0"`
// - Otherwise marshals as an object
func (s ServiceConfig) MarshalYAML() (interface{}, error) {
	if s.Version == "" && s.Port == 0 && s.Memory == "" {
		return s.Enabled, nil
	}
	if s.Port == 0 && s.Memory == "" {
		return s.Version, nil
	}
	// Return as struct — use an alias to avoid infinite recursion
	type plain ServiceConfig
	return plain(s), nil
}

// GetRoot returns the document root, defaulting to "pub"
// Use GetRootForType when the project type is known
func (d *Domain) GetRoot() string {
	if d.Root == "" {
		return "pub"
	}
	return d.Root
}

// GetRootForType returns the document root, using the project type default if not explicitly set
func (d *Domain) GetRootForType(projectType string) string {
	if d.Root != "" {
		return d.Root
	}
	return defaultRootForType(projectType)
}

// webrootCandidates lists common webroot directories in priority order.
// Magento-style roots come first, then generic ones.
var webrootCandidates = []string{"pub", "public", "web", "htdocs", "httpdocs"}

// GetRootForProject returns the document root, auto-discovering it from the
// project directory when no explicit root is configured. A WordPress project
// whose core sits in the project directory itself is served from there. Then
// it checks for common webroot directories (pub, public, web, htdocs,
// httpdocs) and returns the first one that exists, which finds Bedrock's
// web/. Falls back to the project-type default.
func (d *Domain) GetRootForProject(projectPath, projectType string) string {
	if d.Root != "" {
		return d.Root
	}
	if projectType == ProjectTypeWordPress && isWordPressRoot(projectPath) {
		return "."
	}
	if detected := discoverRoot(projectPath); detected != "" {
		return detected
	}
	return defaultRootForType(projectType)
}

// isWordPressRoot reports whether dir holds WordPress core itself, as a
// classic installation does.
func isWordPressRoot(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "wp-load.php"))
	return err == nil && !info.IsDir()
}

// discoverRoot checks for common webroot directories inside projectPath
// and returns the first match, or "" if none exist.
func discoverRoot(projectPath string) string {
	for _, candidate := range webrootCandidates {
		info, err := os.Stat(filepath.Join(projectPath, candidate))
		if err == nil && info.IsDir() {
			return candidate
		}
	}
	return ""
}

// IsSSLEnabled returns whether SSL is enabled, defaulting to true
func (d *Domain) IsSSLEnabled() bool {
	if d.SSL == nil {
		return true
	}
	return *d.SSL
}

// GetStoreType returns the Magento run type, defaulting to "store"
func (d *Domain) GetStoreType() string {
	if d.StoreType == "" {
		return "store"
	}
	return d.StoreType
}

// HasMultiStore returns true if any domain has a store code configured
func (c *Config) HasMultiStore() bool {
	for _, d := range c.Domains {
		if d.StoreCode != "" {
			return true
		}
	}
	return false
}

// Validate checks if the configuration is valid
func (c *Config) Validate() error {
	if c.Name == "" {
		return &ValidationError{Field: "name", Message: "name is required"}
	}
	if !ValidProjectName(c.Name) {
		return &ValidationError{
			Field:   "name",
			Message: fmt.Sprintf("%q is not valid, %s", c.Name, ProjectNameRule),
		}
	}
	// An unknown type would otherwise get the Magento vhost without a word.
	if !ValidProjectType(c.Type) {
		return &ValidationError{
			Field:   "type",
			Message: fmt.Sprintf("%q is not a valid project type, expected one of: %s", c.Type, strings.Join(ProjectTypes, ", ")),
		}
	}
	if len(c.Domains) == 0 {
		return &ValidationError{Field: "domains", Message: "at least one domain is required"}
	}
	for i, d := range c.Domains {
		if d.Host == "" {
			return &ValidationError{Field: "domains", Message: "domain host is required", Index: i}
		}
		if !ValidHost(d.Host) {
			return &ValidationError{
				Field:   "domains",
				Message: fmt.Sprintf("host %q is not a valid hostname", d.Host),
				Index:   i,
			}
		}
		if d.StoreCode != "" && !ValidStoreCode(d.StoreCode) {
			return &ValidationError{
				Field:   "domains",
				Message: fmt.Sprintf("store_code %q is not valid, it may only contain letters, digits and underscores and must start with a letter", d.StoreCode),
				Index:   i,
			}
		}
	}
	if c.PHP == "" {
		return &ValidationError{Field: "php", Message: "php version is required"}
	}
	if !phpVersionPattern.MatchString(c.PHP) {
		return &ValidationError{
			Field:   "php",
			Message: fmt.Sprintf("%q is not a valid PHP version, expected a version like \"8.3\"", c.PHP),
		}
	}
	if _, err := c.Services.Database(); err != nil {
		return &ValidationError{Field: "services", Message: strings.TrimPrefix(err.Error(), "services: ")}
	}
	// Magento and WordPress cannot run on PostgreSQL; the project would only
	// fail later, during installation.
	if c.Services.HasPostgres() && c.GetType() != ProjectTypeLaravel {
		return &ValidationError{
			Field:   "services",
			Message: fmt.Sprintf("postgres is only supported for type: laravel, this project is type: %s", c.GetType()),
		}
	}
	for i, d := range c.Domains {
		if !validStoreTypes[d.StoreType] {
			return &ValidationError{
				Field:   "domains",
				Message: fmt.Sprintf("store_type %q is not valid, expected \"store\" or \"website\"", d.StoreType),
				Index:   i,
			}
		}
	}
	return nil
}

// DatabaseName returns the sanitized database name
// MySQL doesn't handle hyphens well in database names, so we replace them with underscores
func (c *Config) DatabaseName() string {
	return strings.ReplaceAll(c.Name, "-", "_")
}

// ValidationError represents a configuration validation error
type ValidationError struct {
	Field   string
	Message string
	Index   int
}

func (e *ValidationError) Error() string {
	if e.Index > 0 {
		return fmt.Sprintf("%s[%d]: %s", e.Field, e.Index, e.Message)
	}
	return e.Field + ": " + e.Message
}

// HasMySQL returns true if MySQL service is configured
func (s *Services) HasMySQL() bool {
	return s.MySQL != nil && s.MySQL.Enabled
}

// HasMariaDB returns true if MariaDB service is configured
func (s *Services) HasMariaDB() bool {
	return s.MariaDB != nil && s.MariaDB.Enabled
}

// HasRedis returns true if Redis service is configured
func (s *Services) HasRedis() bool {
	return s.Redis != nil && s.Redis.Enabled
}

// HasValkey returns true if Valkey service is configured
func (s *Services) HasValkey() bool {
	return s.Valkey != nil && s.Valkey.Enabled
}

// HasCacheService returns true if any Redis-compatible cache service (Redis or Valkey) is configured
func (s *Services) HasCacheService() bool {
	return s.HasRedis() || s.HasValkey()
}

// GetCacheServiceName returns the Docker compose service name for the cache service
func (s *Services) GetCacheServiceName() string {
	if s.HasValkey() {
		return "valkey"
	}
	return "redis"
}

// GetCacheServiceDisplayName returns a human-readable name for the cache service
func (s *Services) GetCacheServiceDisplayName() string {
	if s.HasValkey() {
		return "Valkey"
	}
	return "Redis"
}

// HasOpenSearch returns true if OpenSearch service is configured
func (s *Services) HasOpenSearch() bool {
	return s.OpenSearch != nil && s.OpenSearch.Enabled
}

// HasElasticsearch returns true if Elasticsearch service is configured
func (s *Services) HasElasticsearch() bool {
	return s.Elasticsearch != nil && s.Elasticsearch.Enabled
}

// HasRabbitMQ returns true if RabbitMQ service is configured
func (s *Services) HasRabbitMQ() bool {
	return s.RabbitMQ != nil && s.RabbitMQ.Enabled
}

// HasMailpit returns true if Mailpit service is configured
func (s *Services) HasMailpit() bool {
	return s.Mailpit != nil && s.Mailpit.Enabled
}

// HasVarnish returns true if Varnish service is configured
func (s *Services) HasVarnish() bool {
	return s.Varnish != nil && s.Varnish.Enabled
}

// HasPhpMyAdmin returns true if phpMyAdmin service is configured
func (s *Services) HasPhpMyAdmin() bool {
	return s.PhpMyAdmin != nil && s.PhpMyAdmin.Enabled
}

// HasPostgres reports whether the project uses PostgreSQL.
func (s *Services) HasPostgres() bool {
	return s.Postgres != nil && s.Postgres.Enabled
}

// databaseServices returns the services entry of every database engine, keyed
// by engine name.
func (s *Services) databaseServices() map[string]*ServiceConfig {
	return map[string]*ServiceConfig{
		"mysql":    s.MySQL,
		"mariadb":  s.MariaDB,
		"postgres": s.Postgres,
	}
}

// DatabaseEngines returns the names of the database engines the project
// enables, in database.Names order. A valid configuration has at most one.
func (s *Services) DatabaseEngines() []string {
	svcs := s.databaseServices()
	var names []string
	for _, name := range database.Names() {
		if svc := svcs[name]; svc != nil && svc.Enabled {
			names = append(names, name)
		}
	}
	return names
}

// Database returns the project's database instance, or nil when the project
// has no database. It fails for more than one engine or an invalid version.
func (s *Services) Database() (*database.Instance, error) {
	engines := s.DatabaseEngines()
	switch len(engines) {
	case 0:
		return nil, nil
	case 1:
	default:
		return nil, fmt.Errorf("services: only one database engine can be enabled, found %s", strings.Join(engines, " and "))
	}
	inst, err := database.New(engines[0], s.databaseServices()[engines[0]].Version)
	if err != nil {
		return nil, fmt.Errorf("services.%s: %w", engines[0], err)
	}
	return &inst, nil
}

// GetDatabaseService returns the configured database service
func (s *Services) GetDatabaseService() *ServiceConfig {
	if engines := s.DatabaseEngines(); len(engines) > 0 {
		return s.databaseServices()[engines[0]]
	}
	return nil
}

// GetSearchService returns the configured search service (OpenSearch or Elasticsearch)
func (s *Services) GetSearchService() *ServiceConfig {
	if s.HasOpenSearch() {
		return s.OpenSearch
	}
	if s.HasElasticsearch() {
		return s.Elasticsearch
	}
	return nil
}

// hostLabel is one DNS label: letters, digits and inner hyphens.
const hostLabel = `[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?`

// hostPattern accepts a hostname, optionally with a leading wildcard label.
var hostPattern = regexp.MustCompile(`^(\*\.)?` + hostLabel + `(\.` + hostLabel + `)*$`)

// storeCodePattern is the rule Magento itself applies to store and website codes.
var storeCodePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

// projectNamePattern keeps a name usable as a file name, an nginx identifier
// and a database name.
var projectNamePattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

// ProjectNameRule describes projectNamePattern in error messages.
const ProjectNameRule = "it may only contain letters, digits, dots, hyphens and underscores and must start with a letter, digit or underscore"

// phpVersionPattern accepts "8.3", "83" and "php8.3". The version becomes part
// of the path of the PHP binary MageBox runs.
var phpVersionPattern = regexp.MustCompile(`^(php|PHP)?[0-9]+(\.[0-9]+)*$`)

// ValidProjectName reports whether name is safe to use in paths, in nginx and
// PHP-FPM configuration, and as an argument to database clients: psql and
// pg_dump read a name containing "=" as a connection string.
func ValidProjectName(name string) bool {
	return projectNamePattern.MatchString(name)
}

// ProjectNameFrom turns a directory name into a valid project name.
func ProjectNameFrom(dir string) string {
	name := strings.Trim(invalidNameChars.ReplaceAllString(dir, "-"), "-.")
	if name == "" {
		return "project"
	}
	return name
}

var invalidNameChars = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

// ValidHost reports whether host is a hostname that is safe to write into nginx
// and certificate configuration. Hosts end up unquoted in shared nginx files,
// so anything else could change the meaning of the configuration.
func ValidHost(host string) bool {
	return len(host) <= 253 && hostPattern.MatchString(host)
}

// ValidStoreCode reports whether code is a Magento store or website code. Codes
// are written into the nginx store map shared by every project.
func ValidStoreCode(code string) bool {
	return storeCodePattern.MatchString(code)
}

// validStoreTypes are the values Magento understands for MAGE_RUN_TYPE.
var validStoreTypes = map[string]bool{"": true, "store": true, "website": true}

// MigrateDeprecatedKeys copies settings from the names they had before 2.2.0 and
// returns a warning for each one found, so a project keeps working while its
// owner is told what to rename.
func (c *Config) MigrateDeprecatedKeys() []string {
	var warnings []string
	for i := range c.Domains {
		domain := &c.Domains[i]
		if domain.MageRunCode != "" && domain.StoreCode == "" {
			domain.StoreCode = domain.MageRunCode
			warnings = append(warnings, fmt.Sprintf("domain %s: 'mage_run_code' is deprecated, rename it to 'store_code'", domain.Host))
		}
		if domain.MageRunType != "" && domain.StoreType == "" {
			domain.StoreType = domain.MageRunType
			warnings = append(warnings, fmt.Sprintf("domain %s: 'mage_run_type' is deprecated, rename it to 'store_type'", domain.Host))
		}
	}
	return warnings
}
