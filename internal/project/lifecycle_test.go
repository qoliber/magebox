package project

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"qoliber/magebox/internal/config"
	"qoliber/magebox/internal/platform"
)

func setupTestManager(t *testing.T) (*Manager, string) {
	tmpDir := t.TempDir()
	p := &platform.Platform{
		Type:    platform.Linux,
		HomeDir: tmpDir,
	}
	m := NewManager(p)
	return m, tmpDir
}

func TestNewManager(t *testing.T) {
	m, _ := setupTestManager(t)

	if m.platform == nil {
		t.Error("platform should not be nil")
	}
	if m.sslManager == nil {
		t.Error("sslManager should not be nil")
	}
	if m.vhostGenerator == nil {
		t.Error("vhostGenerator should not be nil")
	}
	if m.poolGenerator == nil {
		t.Error("poolGenerator should not be nil")
	}
	if m.composeGen == nil {
		t.Error("composeGen should not be nil")
	}
	if m.hostsManager == nil {
		t.Error("hostsManager should not be nil")
	}
	if m.phpDetector == nil {
		t.Error("phpDetector should not be nil")
	}
}

func TestManager_Init(t *testing.T) {
	m, tmpDir := setupTestManager(t)
	// Use temp dir as HOME so global config defaults apply (TLD=test)
	t.Setenv("HOME", tmpDir)

	projectPath := filepath.Join(tmpDir, "myproject")
	if err := os.MkdirAll(projectPath, 0755); err != nil {
		t.Fatalf("failed to create project dir: %v", err)
	}

	err := m.Init(projectPath, "mystore", "magento", "8.2")
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// Check that .magebox.yaml file was created
	configPath := filepath.Join(projectPath, config.ConfigFileName)
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		t.Errorf("%s file should have been created", config.ConfigFileName)
	}

	// Read and verify content
	content, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("failed to read config: %v", err)
	}

	contentStr := string(content)
	checks := []string{
		"name: mystore",
		"host: mystore.test",
		"php:",
		"mysql:",
		"redis:",
	}

	for _, check := range checks {
		if !strings.Contains(contentStr, check) {
			t.Errorf("Config should contain %q", check)
		}
	}
}

func TestManager_InitRespectsGlobalDefaults(t *testing.T) {
	m, tmpDir := setupTestManager(t)
	// Use temp dir as HOME so we can write a custom global config
	t.Setenv("HOME", tmpDir)

	// Create a global config with custom defaults
	mageboxDir := filepath.Join(tmpDir, ".magebox")
	if err := os.MkdirAll(mageboxDir, 0755); err != nil {
		t.Fatalf("failed to create .magebox dir: %v", err)
	}
	globalConfig := `dns_mode: dnsmasq
default_php: "8.4"
tld: localhost
default_services:
  mysql: "8.4"
  redis: true
  rabbitmq: true
`
	if err := os.WriteFile(filepath.Join(mageboxDir, "config.yaml"), []byte(globalConfig), 0644); err != nil {
		t.Fatalf("failed to write global config: %v", err)
	}

	projectPath := filepath.Join(tmpDir, "myproject")
	if err := os.MkdirAll(projectPath, 0755); err != nil {
		t.Fatalf("failed to create project dir: %v", err)
	}

	err := m.Init(projectPath, "mystore", "magento", "8.4")
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(projectPath, config.ConfigFileName))
	if err != nil {
		t.Fatalf("failed to read config: %v", err)
	}

	contentStr := string(content)

	// Should use PHP 8.4 from global config, not hardcoded 8.2
	if !strings.Contains(contentStr, `php: "8.4"`) {
		t.Errorf("Config should use default_php from global config (8.4), got:\n%s", contentStr)
	}

	// Should use MySQL 8.4 from global config
	if !strings.Contains(contentStr, `mysql: "8.4"`) {
		t.Errorf("Config should use default mysql version from global config (8.4), got:\n%s", contentStr)
	}

	// Should use localhost TLD from global config
	if !strings.Contains(contentStr, "mystore.localhost") {
		t.Errorf("Config should use TLD from global config (localhost), got:\n%s", contentStr)
	}

	// Should include rabbitmq from global config defaults
	if !strings.Contains(contentStr, "rabbitmq: true") {
		t.Errorf("Config should include rabbitmq from global defaults, got:\n%s", contentStr)
	}
}

func TestManager_InitWordPress(t *testing.T) {
	m, tmpDir := setupTestManager(t)
	t.Setenv("HOME", tmpDir)

	// Magento-minded global defaults: WordPress should not inherit search or queue
	mageboxDir := filepath.Join(tmpDir, ".magebox")
	if err := os.MkdirAll(mageboxDir, 0755); err != nil {
		t.Fatal(err)
	}
	globalConfig := `default_services:
  mysql: "8.4"
  valkey: true
  opensearch: "2.19"
  rabbitmq: true
  mailpit: true
`
	if err := os.WriteFile(filepath.Join(mageboxDir, "config.yaml"), []byte(globalConfig), 0644); err != nil {
		t.Fatal(err)
	}

	projectPath := filepath.Join(tmpDir, "myblog")
	if err := os.MkdirAll(projectPath, 0755); err != nil {
		t.Fatal(err)
	}
	if err := m.Init(projectPath, "myblog", config.ProjectTypeWordPress, "8.3"); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(projectPath, config.ConfigFileName))
	if err != nil {
		t.Fatal(err)
	}
	contentStr := string(content)

	for _, want := range []string{"type: wordpress", `mysql: "8.4"`, "valkey: true", "mailpit: true"} {
		if !strings.Contains(contentStr, want) {
			t.Errorf("config should contain %q, got:\n%s", want, contentStr)
		}
	}
	for _, unwanted := range []string{"opensearch", "rabbitmq"} {
		if strings.Contains(contentStr, unwanted) {
			t.Errorf("WordPress config should not contain %q, got:\n%s", unwanted, contentStr)
		}
	}

	// The written file must load and validate as a WordPress project
	cfg, err := config.LoadFromPath(projectPath)
	if err != nil {
		t.Fatalf("written config does not load: %v", err)
	}
	if !cfg.IsWordPress() {
		t.Errorf("GetType() = %q, want wordpress", cfg.GetType())
	}
}

func TestManager_InitTypeLine(t *testing.T) {
	tests := []struct {
		projectType string
		wantLine    bool
	}{
		{config.ProjectTypeMagento, false},
		{config.ProjectTypeLaravel, true},
		{config.ProjectTypeWordPress, true},
	}
	for _, tt := range tests {
		t.Run(tt.projectType, func(t *testing.T) {
			m, tmpDir := setupTestManager(t)
			t.Setenv("HOME", tmpDir)
			if err := m.Init(tmpDir, "proj", tt.projectType, "8.3"); err != nil {
				t.Fatalf("Init failed: %v", err)
			}
			content, err := os.ReadFile(filepath.Join(tmpDir, config.ConfigFileName))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(content), "\ntype: "); got != tt.wantLine {
				t.Errorf("type line present = %v, want %v, got:\n%s", got, tt.wantLine, content)
			}
		})
	}
}

func TestManager_InitUnknownType(t *testing.T) {
	m, tmpDir := setupTestManager(t)
	t.Setenv("HOME", tmpDir)

	if err := m.Init(tmpDir, "proj", "symfony", "8.3"); err == nil {
		t.Fatal("Init should reject an unknown project type")
	}
	if _, err := os.Stat(filepath.Join(tmpDir, config.ConfigFileName)); !os.IsNotExist(err) {
		t.Errorf("no %s should be written for an unknown type", config.ConfigFileName)
	}
}

func TestManager_InitAlreadyExists(t *testing.T) {
	m, tmpDir := setupTestManager(t)

	projectPath := filepath.Join(tmpDir, "myproject")
	if err := os.MkdirAll(projectPath, 0755); err != nil {
		t.Fatalf("failed to create project dir: %v", err)
	}

	// Create first time
	if err := m.Init(projectPath, "mystore", "magento", "8.2"); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// Try to create again - should fail
	err := m.Init(projectPath, "mystore", "magento", "8.2")
	if err == nil {
		t.Errorf("Init should fail when %s already exists", config.ConfigFileName)
	}
}

func TestManager_ValidateConfig(t *testing.T) {
	m, tmpDir := setupTestManager(t)

	projectPath := filepath.Join(tmpDir, "myproject")
	if err := os.MkdirAll(projectPath, 0755); err != nil {
		t.Fatalf("failed to create project dir: %v", err)
	}

	// Create a valid .magebox file
	configContent := `name: mystore
domains:
  - host: mystore.test
php: "8.2"
services:
  mysql: "8.0"
`
	if err := os.WriteFile(filepath.Join(projectPath, config.ConfigFileName), []byte(configContent), 0644); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}

	cfg, warnings, err := m.ValidateConfig(projectPath)
	if err != nil {
		t.Fatalf("ValidateConfig failed: %v", err)
	}

	if cfg.Name != "mystore" {
		t.Errorf("Name = %v, want mystore", cfg.Name)
	}

	// Should have warning about PHP not being installed (in test environment)
	hasPhpWarning := false
	for _, w := range warnings {
		if strings.Contains(w, "PHP") && strings.Contains(w, "not installed") {
			hasPhpWarning = true
			break
		}
	}
	if !hasPhpWarning {
		t.Log("Expected PHP not installed warning (may pass if PHP is installed)")
	}
}

func TestManager_ValidateConfigMissingFile(t *testing.T) {
	m, tmpDir := setupTestManager(t)

	projectPath := filepath.Join(tmpDir, "nonexistent")

	_, _, err := m.ValidateConfig(projectPath)
	if err == nil {
		t.Errorf("ValidateConfig should fail for missing %s file", config.ConfigFileName)
	}
}

func TestStartResult(t *testing.T) {
	result := &StartResult{
		ProjectPath: "/path/to/project",
		PHPVersion:  "8.2",
		Domains:     []string{"mystore.test"},
		Services:    []ServiceStatus{{Name: "PHP-FPM 8.2"}, {Name: "Nginx"}, {Name: "MySQL 8.0"}},
		Errors:      make([]error, 0),
		Warnings:    make([]string, 0),
	}

	if result.ProjectPath != "/path/to/project" {
		t.Error("ProjectPath should be set")
	}
	if len(result.Services) != 3 {
		t.Errorf("Services count = %d, want 3", len(result.Services))
	}
}

func TestProjectStatus(t *testing.T) {
	status := &ProjectStatus{
		Name:       "mystore",
		Path:       "/path/to/project",
		PHPVersion: "8.2",
		Domains:    []string{"mystore.test", "api.mystore.test"},
		Services: map[string]ServiceStatus{
			"nginx": {Name: "Nginx", IsRunning: true},
			"mysql": {Name: "MySQL 8.0", IsRunning: true, Port: 33080},
		},
	}

	if status.Name != "mystore" {
		t.Error("Name should be set")
	}
	if len(status.Domains) != 2 {
		t.Errorf("Domains count = %d, want 2", len(status.Domains))
	}
	if !status.Services["nginx"].IsRunning {
		t.Error("Nginx should be running")
	}
}

func TestServiceStatus(t *testing.T) {
	status := ServiceStatus{
		Name:      "MySQL 8.0",
		IsRunning: true,
		Port:      33080,
	}

	if status.Name != "MySQL 8.0" {
		t.Error("Name should be set")
	}
	if !status.IsRunning {
		t.Error("IsRunning should be true")
	}
	if status.Port != 33080 {
		t.Errorf("Port = %d, want 33080", status.Port)
	}
}

func TestPHPNotInstalledError(t *testing.T) {
	p := &platform.Platform{Type: platform.Linux}
	err := &PHPNotInstalledError{
		Version:  "8.3",
		Platform: p,
	}

	msg := err.Error()

	if !strings.Contains(msg, "PHP 8.3") {
		t.Error("Error should mention PHP version")
	}
	if !strings.Contains(msg, "not found") {
		t.Error("Error should mention not found")
	}
	if !strings.Contains(msg, "Install") {
		t.Error("Error should contain install instructions")
	}
}

func TestDockerServiceStatuses(t *testing.T) {
	tests := []struct {
		name     string
		services string
		running  []string
		want     []ServiceStatus
	}{
		{
			name:     "only running containers count as running",
			services: "  mysql: \"8.0\"\n  redis: true\n  opensearch: \"2.19.4\"\n",
			running:  []string{"mysql80", "mailpit", "mariadb114"},
			want: []ServiceStatus{
				{Name: "MySQL 8.0", IsRunning: true},
				{Name: "Redis"},
				{Name: "OpenSearch 2.19.4"},
				{Name: "Mailpit", IsRunning: true},
			},
		},
		{
			name:     "nothing runs without Docker",
			services: "  mysql: \"8.0\"\n",
			want:     []ServiceStatus{{Name: "MySQL 8.0"}, {Name: "Mailpit"}},
		},
		{
			name:     "Valkey is listed",
			services: "  mysql: \"8.0\"\n  valkey: true\n",
			running:  []string{"mysql80", "valkey", "mailpit"},
			want: []ServiceStatus{
				{Name: "MySQL 8.0", IsRunning: true},
				{Name: "Valkey", IsRunning: true},
				{Name: "Mailpit", IsRunning: true},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			content := "name: mystore\ndomains:\n  - host: mystore.test\nphp: \"8.2\"\nservices:\n" + tt.services
			if err := os.WriteFile(filepath.Join(dir, config.ConfigFileName), []byte(content), 0644); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.LoadFromPath(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got := dockerServiceStatuses(cfg, tt.running); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("dockerServiceStatuses() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// startDocker must report a missing daemon once, and a container that stopped,
// instead of listing configured services as running.
func TestManager_startDocker(t *testing.T) {
	tests := []struct {
		name        string
		script      string // fake docker CLI
		wantError   string
		wantRunning []string
	}{
		{
			name:      "daemon unreachable",
			script:    "echo 'Cannot connect to the Docker daemon' >&2; exit 1",
			wantError: "tcp://192.0.2.1:2375 is not reachable",
		},
		{
			name:        "container stopped after start",
			script:      `case "$*" in *"--services"*) echo mailpit;; esac; exit 0`,
			wantError:   "Redis stopped right after it was started",
			wantRunning: []string{"Mailpit"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\n"+tt.script+"\n"), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+":/usr/bin:/bin")
			t.Setenv("DOCKER_HOST", "tcp://192.0.2.1:2375") // remote: never started
			t.Setenv("MAGEBOX_TEST_MODE", "")

			m, _ := setupTestManager(t)
			cfg := &config.Config{Name: "mystore", PHP: "8.2"}
			cfg.Services.Redis = &config.ServiceConfig{Enabled: true}

			result := &StartResult{}
			var running []string
			for _, svc := range m.startDocker(cfg, result) {
				if svc.IsRunning {
					running = append(running, svc.Name)
				}
			}
			if !reflect.DeepEqual(running, tt.wantRunning) {
				t.Errorf("running = %v, want %v", running, tt.wantRunning)
			}
			if len(result.Errors) != 1 || !strings.Contains(result.Errors[0].Error(), tt.wantError) {
				t.Errorf("Errors = %v, want one containing %q", result.Errors, tt.wantError)
			}
			if len(result.Warnings) != 0 {
				t.Errorf("Warnings = %v, want none", result.Warnings)
			}
		})
	}
}

// init writes exactly one database engine: PostgreSQL for a Laravel project
// when it is the configured default, otherwise MySQL, otherwise MariaDB.
func TestManager_InitDatabaseEngine(t *testing.T) {
	tests := []struct {
		name        string
		defaults    string
		projectType string
		want        string
		unwanted    []string
	}{
		{"laravel takes the postgres default", "  mysql: \"8.0\"\n  postgres: \"18\"\n", config.ProjectTypeLaravel, `postgres: "18"`, []string{"mysql", "mariadb"}},
		{"magento ignores the postgres default", "  mysql: \"8.0\"\n  postgres: \"18\"\n", config.ProjectTypeMagento, `mysql: "8.0"`, []string{"postgres", "mariadb"}},
		{"mysql wins over mariadb", "  mysql: \"8.4\"\n  mariadb: \"10.6\"\n", config.ProjectTypeMagento, `mysql: "8.4"`, []string{"mariadb", "postgres"}},
		{"mariadb when it is the only default", "  mariadb: \"11.4\"\n", config.ProjectTypeWordPress, `mariadb: "11.4"`, []string{"mysql", "postgres"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, tmpDir := setupTestManager(t)
			t.Setenv("HOME", tmpDir)
			if err := os.MkdirAll(filepath.Join(tmpDir, ".magebox"), 0755); err != nil {
				t.Fatal(err)
			}
			global := "default_services:\n" + tt.defaults
			if err := os.WriteFile(filepath.Join(tmpDir, ".magebox", "config.yaml"), []byte(global), 0644); err != nil {
				t.Fatal(err)
			}
			projectPath := filepath.Join(tmpDir, "proj")
			if err := os.MkdirAll(projectPath, 0755); err != nil {
				t.Fatal(err)
			}
			if err := m.Init(projectPath, "proj", tt.projectType, "8.3"); err != nil {
				t.Fatalf("Init: %v", err)
			}
			content, err := os.ReadFile(filepath.Join(projectPath, config.ConfigFileName))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(content), tt.want) {
				t.Errorf("config should contain %s, got:\n%s", tt.want, content)
			}
			for _, u := range tt.unwanted {
				if strings.Contains(string(content), u+":") {
					t.Errorf("config should not contain %s, got:\n%s", u, content)
				}
			}
			// What init writes must load and validate
			if _, err := config.LoadFromPath(projectPath); err != nil {
				t.Errorf("written config does not load: %v", err)
			}
		})
	}
}

func TestProjectComposeServices_Database(t *testing.T) {
	tests := []struct {
		services config.Services
		want     string
	}{
		{config.Services{MySQL: &config.ServiceConfig{Enabled: true, Version: "8.0"}}, "mysql80"},
		{config.Services{MariaDB: &config.ServiceConfig{Enabled: true, Version: "10.11"}}, "mariadb1011"},
		{config.Services{Postgres: &config.ServiceConfig{Enabled: true, Version: "18"}}, "postgres18"},
	}
	for _, tt := range tests {
		services := projectComposeServices(&config.Config{Services: tt.services})
		if len(services) == 0 || services[0].name != tt.want {
			t.Errorf("projectComposeServices() = %v, want %s first", services, tt.want)
		}
	}
}

func TestRequiredDatabaseExtension(t *testing.T) {
	tests := []struct {
		name     string
		cfg      *config.Config
		env      string // .env contents, "" for no file
		expected string // module, "" for none
	}{
		{"laravel on postgres", &config.Config{Type: "laravel", Services: config.Services{Postgres: &config.ServiceConfig{Enabled: true, Version: "18"}}}, "", "pdo_pgsql"},
		{"postgres wins over a sqlite .env", &config.Config{Type: "laravel", Services: config.Services{Postgres: &config.ServiceConfig{Enabled: true, Version: "18"}}}, "DB_CONNECTION=sqlite\n", "pdo_pgsql"},
		{"laravel on sqlite", &config.Config{Type: "laravel"}, "APP_NAME=x\nDB_CONNECTION=sqlite\n", "pdo_sqlite"},
		{"quoted value with spaces", &config.Config{Type: "laravel"}, "  export DB_CONNECTION = \"sqlite\"\n", "pdo_sqlite"},
		{"inline comment", &config.Config{Type: "laravel"}, "DB_CONNECTION=sqlite # local\n", "pdo_sqlite"},
		{"last assignment wins", &config.Config{Type: "laravel"}, "DB_CONNECTION=sqlite\nDB_CONNECTION=mysql\n", ""},
		{"commented out", &config.Config{Type: "laravel"}, "# DB_CONNECTION=sqlite\nDB_CONNECTION=mysql\n", ""},
		{"laravel on mysql", &config.Config{Type: "laravel", Services: config.Services{MySQL: &config.ServiceConfig{Enabled: true, Version: "8.0"}}}, "DB_CONNECTION=mysql\n", ""},
		{"laravel without .env", &config.Config{Type: "laravel"}, "", ""},
		{"magento ignores .env", &config.Config{}, "DB_CONNECTION=sqlite\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.env != "" {
				if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(tt.env), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			got := ""
			if ext := requiredDatabaseExtension(dir, tt.cfg); ext != nil {
				got = ext.module
			}
			if got != tt.expected {
				t.Errorf("requiredDatabaseExtension() = %q, want %q", got, tt.expected)
			}
		})
	}
}
