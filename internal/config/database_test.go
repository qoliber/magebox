package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func svc(version string) *ServiceConfig {
	return &ServiceConfig{Enabled: true, Version: version}
}

func TestServicesDatabase(t *testing.T) {
	tests := []struct {
		name      string
		services  Services
		wantLabel string // empty for no database
		wantErr   string
	}{
		{name: "no database", services: Services{}},
		{name: "disabled engine", services: Services{MySQL: &ServiceConfig{Enabled: false, Version: "8.0"}}},
		{name: "mysql", services: Services{MySQL: svc("8.4")}, wantLabel: "MySQL 8.4"},
		{name: "mariadb", services: Services{MariaDB: svc("10.11")}, wantLabel: "MariaDB 10.11"},
		{name: "postgres", services: Services{Postgres: svc("18")}, wantLabel: "PostgreSQL 18"},
		{name: "mysql: true takes the default version", services: Services{MySQL: &ServiceConfig{Enabled: true}}, wantLabel: "MySQL 8.0"},
		{name: "unlisted version still works", services: Services{MariaDB: svc("12.3")}, wantLabel: "MariaDB 12.3"},
		{name: "two engines", services: Services{MySQL: svc("8.0"), MariaDB: svc("10.6")}, wantErr: "only one database engine"},
		{name: "invalid version", services: Services{Postgres: svc("latest")}, wantErr: "services.postgres"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, err := tt.services.Database()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want one containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			got := ""
			if db != nil {
				got = db.Label()
			}
			if got != tt.wantLabel {
				t.Errorf("Database() = %q, want %q", got, tt.wantLabel)
			}
		})
	}
}

func TestValidateDatabase(t *testing.T) {
	base := func(projectType string, services Services) Config {
		return Config{Name: "app", Type: projectType, Domains: []Domain{{Host: "app.test"}}, PHP: "8.3", Services: services}
	}
	tests := []struct {
		name    string
		config  Config
		wantErr string
	}{
		{"laravel on postgres", base(ProjectTypeLaravel, Services{Postgres: svc("18")}), ""},
		{"magento on postgres", base("", Services{Postgres: svc("18")}), "only supported for type: laravel"},
		{"wordpress on postgres", base(ProjectTypeWordPress, Services{Postgres: svc("18")}), "only supported for type: laravel"},
		{"mysql and mariadb", base("", Services{MySQL: svc("8.0"), MariaDB: svc("10.6")}), "only one database engine"},
		{"invalid mysql version", base("", Services{MySQL: svc("8")}), "MySQL version \"8\" is not valid"},
		{"magento on mariadb", base("", Services{MariaDB: svc("11.4")}), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want one containing %q", err, tt.wantErr)
			}
			if ve, ok := err.(*ValidationError); !ok || ve.Field != "services" {
				t.Errorf("error = %#v, want a ValidationError on services", err)
			}
		})
	}
}

// A local override naming a database engine switches the project to it,
// without having to disable the team's engine as well.
func TestLoaderLocalOverrideSwitchesDatabaseEngine(t *testing.T) {
	tests := []struct {
		name      string
		main      string
		local     string
		wantLabel string
	}{
		{"mysql to mariadb", "mysql: \"8.0\"", "mariadb: \"11.4\"", "MariaDB 11.4"},
		{"mysql version bump", "mysql: \"8.0\"", "mysql: \"8.4\"", "MySQL 8.4"},
		{"other services leave the engine alone", "mysql: \"8.0\"", "redis: true", "MySQL 8.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			mainCfg := "name: shop\ndomains:\n  - host: shop.test\nphp: \"8.3\"\nservices:\n  " + tt.main + "\n"
			localCfg := "services:\n  " + tt.local + "\n"
			if err := os.WriteFile(filepath.Join(dir, ".magebox.yaml"), []byte(mainCfg), 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, ".magebox.local.yaml"), []byte(localCfg), 0644); err != nil {
				t.Fatal(err)
			}
			cfg, err := NewLoader(dir).Load()
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			db, err := cfg.Services.Database()
			if err != nil || db == nil {
				t.Fatalf("Database() = %v, %v", db, err)
			}
			if db.Label() != tt.wantLabel {
				t.Errorf("database = %s, want %s", db.Label(), tt.wantLabel)
			}
		})
	}
}

func TestLoaderPostgresConfig(t *testing.T) {
	dir := t.TempDir()
	content := "name: api\ntype: laravel\ndomains:\n  - host: api.test\nphp: \"8.3\"\nservices:\n  postgres:\n    version: \"17\"\n    memory: \"1g\"\n"
	if err := os.WriteFile(filepath.Join(dir, ".magebox.yaml"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := NewLoader(dir).Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Services.HasPostgres() || cfg.Services.Postgres.Memory != "1g" {
		t.Fatalf("postgres = %+v", cfg.Services.Postgres)
	}
	if got := cfg.Services.DatabaseEngines(); strings.Join(got, ",") != "postgres" {
		t.Errorf("DatabaseEngines() = %v", got)
	}
}
