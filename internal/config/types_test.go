package config

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestDomain_GetRoot(t *testing.T) {
	tests := []struct {
		name     string
		domain   Domain
		expected string
	}{
		{
			name:     "default root when empty",
			domain:   Domain{Host: "test.test"},
			expected: "pub",
		},
		{
			name:     "custom root",
			domain:   Domain{Host: "test.test", Root: "public"},
			expected: "public",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.domain.GetRoot(); got != tt.expected {
				t.Errorf("GetRoot() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestDomain_IsSSLEnabled(t *testing.T) {
	boolPtr := func(b bool) *bool { return &b }

	tests := []struct {
		name     string
		domain   Domain
		expected bool
	}{
		{
			name:     "default SSL enabled when nil",
			domain:   Domain{Host: "test.test"},
			expected: true,
		},
		{
			name:     "SSL explicitly enabled",
			domain:   Domain{Host: "test.test", SSL: boolPtr(true)},
			expected: true,
		},
		{
			name:     "SSL explicitly disabled",
			domain:   Domain{Host: "test.test", SSL: boolPtr(false)},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.domain.IsSSLEnabled(); got != tt.expected {
				t.Errorf("IsSSLEnabled() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestConfig_Validate(t *testing.T) {
	tests := []struct {
		name        string
		config      Config
		expectError bool
		errorField  string
	}{
		{
			name: "valid config",
			config: Config{
				Name:    "mystore",
				Domains: []Domain{{Host: "mystore.test"}},
				PHP:     "8.2",
			},
			expectError: false,
		},
		{
			name: "missing name",
			config: Config{
				Domains: []Domain{{Host: "mystore.test"}},
				PHP:     "8.2",
			},
			expectError: true,
			errorField:  "name",
		},
		{
			name: "missing domains",
			config: Config{
				Name: "mystore",
				PHP:  "8.2",
			},
			expectError: true,
			errorField:  "domains",
		},
		{
			name: "empty domains",
			config: Config{
				Name:    "mystore",
				Domains: []Domain{},
				PHP:     "8.2",
			},
			expectError: true,
			errorField:  "domains",
		},
		{
			name: "domain without host",
			config: Config{
				Name:    "mystore",
				Domains: []Domain{{Root: "pub"}},
				PHP:     "8.2",
			},
			expectError: true,
			errorField:  "domains",
		},
		{
			name: "missing php",
			config: Config{
				Name:    "mystore",
				Domains: []Domain{{Host: "mystore.test"}},
			},
			expectError: true,
			errorField:  "php",
		},
		{
			name: "laravel type",
			config: Config{
				Name:    "myapp",
				Type:    ProjectTypeLaravel,
				Domains: []Domain{{Host: "myapp.test"}},
				PHP:     "8.3",
			},
			expectError: false,
		},
		{
			name: "wordpress type",
			config: Config{
				Name:    "myblog",
				Type:    ProjectTypeWordPress,
				Domains: []Domain{{Host: "myblog.test"}},
				PHP:     "8.3",
			},
			expectError: false,
		},
		{
			name: "unknown type",
			config: Config{
				Name:    "myblog",
				Type:    "WordPress",
				Domains: []Domain{{Host: "myblog.test"}},
				PHP:     "8.3",
			},
			expectError: true,
			errorField:  "type",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if tt.expectError {
				if err == nil {
					t.Error("expected error, got nil")
					return
				}
				if ve, ok := err.(*ValidationError); ok {
					if ve.Field != tt.errorField {
						t.Errorf("expected error field %s, got %s", tt.errorField, ve.Field)
					}
				}
			} else {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
			}
		})
	}
}

func TestServiceConfig_UnmarshalYAML(t *testing.T) {
	tests := []struct {
		name            string
		yaml            string
		expectedEnabled bool
		expectedVersion string
		expectedPort    int
	}{
		{
			name:            "version string",
			yaml:            `"8.0"`,
			expectedEnabled: true,
			expectedVersion: "8.0",
		},
		{
			name:            "boolean true",
			yaml:            `true`,
			expectedEnabled: true,
			expectedVersion: "",
		},
		{
			name:            "boolean false",
			yaml:            `false`,
			expectedEnabled: false,
			expectedVersion: "",
		},
		{
			name: "object with version",
			yaml: `
version: "8.0"
port: 3307`,
			expectedEnabled: true,
			expectedVersion: "8.0",
			expectedPort:    3307,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var sc ServiceConfig
			err := yaml.Unmarshal([]byte(tt.yaml), &sc)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if sc.Enabled != tt.expectedEnabled {
				t.Errorf("Enabled = %v, want %v", sc.Enabled, tt.expectedEnabled)
			}
			if sc.Version != tt.expectedVersion {
				t.Errorf("Version = %v, want %v", sc.Version, tt.expectedVersion)
			}
			if sc.Port != tt.expectedPort {
				t.Errorf("Port = %v, want %v", sc.Port, tt.expectedPort)
			}
		})
	}
}

func TestServices_HasMethods(t *testing.T) {
	enabled := &ServiceConfig{Enabled: true, Version: "8.0"}
	disabled := &ServiceConfig{Enabled: false}

	tests := []struct {
		name     string
		services Services
		method   func(*Services) bool
		expected bool
	}{
		{
			name:     "HasMySQL with enabled MySQL",
			services: Services{MySQL: enabled},
			method:   (*Services).HasMySQL,
			expected: true,
		},
		{
			name:     "HasMySQL with disabled MySQL",
			services: Services{MySQL: disabled},
			method:   (*Services).HasMySQL,
			expected: false,
		},
		{
			name:     "HasMySQL with nil",
			services: Services{},
			method:   (*Services).HasMySQL,
			expected: false,
		},
		{
			name:     "HasRedis with enabled Redis",
			services: Services{Redis: enabled},
			method:   (*Services).HasRedis,
			expected: true,
		},
		{
			name:     "HasOpenSearch with enabled OpenSearch",
			services: Services{OpenSearch: enabled},
			method:   (*Services).HasOpenSearch,
			expected: true,
		},
		{
			name:     "HasValkey with enabled Valkey",
			services: Services{Valkey: enabled},
			method:   (*Services).HasValkey,
			expected: true,
		},
		{
			name:     "HasValkey with nil",
			services: Services{},
			method:   (*Services).HasValkey,
			expected: false,
		},
		{
			name:     "HasCacheService with Redis",
			services: Services{Redis: enabled},
			method:   (*Services).HasCacheService,
			expected: true,
		},
		{
			name:     "HasCacheService with Valkey",
			services: Services{Valkey: enabled},
			method:   (*Services).HasCacheService,
			expected: true,
		},
		{
			name:     "HasCacheService with neither",
			services: Services{},
			method:   (*Services).HasCacheService,
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.method(&tt.services); got != tt.expected {
				t.Errorf("got %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestServices_GetDatabaseService(t *testing.T) {
	mysql := &ServiceConfig{Enabled: true, Version: "8.0"}
	mariadb := &ServiceConfig{Enabled: true, Version: "10.6"}

	tests := []struct {
		name            string
		services        Services
		expectedNil     bool
		expectedVersion string
	}{
		{
			name:            "MySQL configured",
			services:        Services{MySQL: mysql},
			expectedNil:     false,
			expectedVersion: "8.0",
		},
		{
			name:            "MariaDB configured",
			services:        Services{MariaDB: mariadb},
			expectedNil:     false,
			expectedVersion: "10.6",
		},
		{
			name:            "MySQL takes precedence over MariaDB",
			services:        Services{MySQL: mysql, MariaDB: mariadb},
			expectedNil:     false,
			expectedVersion: "8.0",
		},
		{
			name:        "no database configured",
			services:    Services{},
			expectedNil: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.services.GetDatabaseService()
			if tt.expectedNil {
				if got != nil {
					t.Errorf("expected nil, got %v", got)
				}
				return
			}
			if got == nil {
				t.Error("expected non-nil, got nil")
				return
			}
			if got.Version != tt.expectedVersion {
				t.Errorf("Version = %v, want %v", got.Version, tt.expectedVersion)
			}
		})
	}
}

func TestDomain_GetRootForProject(t *testing.T) {
	tests := []struct {
		name        string
		domain      Domain
		projectType string
		files       []string // created in the project directory
		dirs        []string // created in the project directory
		expected    string
	}{
		{
			name:        "explicit root wins over WordPress detection",
			domain:      Domain{Host: "blog.test", Root: "htdocs"},
			projectType: ProjectTypeWordPress,
			files:       []string{"wp-load.php"},
			expected:    "htdocs",
		},
		{
			name:        "classic WordPress is served from the project directory",
			projectType: ProjectTypeWordPress,
			files:       []string{"wp-load.php", "index.php"},
			expected:    ".",
		},
		{
			name:        "classic WordPress ignores an unrelated public directory",
			projectType: ProjectTypeWordPress,
			files:       []string{"wp-load.php"},
			dirs:        []string{"public"},
			expected:    ".",
		},
		{
			name:        "Bedrock web directory is discovered",
			projectType: ProjectTypeWordPress,
			files:       []string{"composer.json"},
			dirs:        []string{"web", "web/wp"},
			expected:    "web",
		},
		{
			name:        "empty WordPress project defaults to the project directory",
			projectType: ProjectTypeWordPress,
			expected:    ".",
		},
		{
			name:        "wp-load.php directory does not count",
			projectType: ProjectTypeWordPress,
			dirs:        []string{"wp-load.php", "public"},
			expected:    "public",
		},
		{
			name:        "wp-load.php in a Magento project is ignored",
			projectType: ProjectTypeMagento,
			files:       []string{"wp-load.php"},
			dirs:        []string{"pub"},
			expected:    "pub",
		},
		{
			name:        "empty Laravel project defaults to public",
			projectType: ProjectTypeLaravel,
			expected:    "public",
		},
		{
			name:        "empty Magento project defaults to pub",
			projectType: ProjectTypeMagento,
			expected:    "pub",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, d := range tt.dirs {
				if err := os.MkdirAll(filepath.Join(dir, d), 0755); err != nil {
					t.Fatal(err)
				}
			}
			for _, f := range tt.files {
				if err := os.WriteFile(filepath.Join(dir, f), []byte("<?php\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if got := tt.domain.GetRootForProject(dir, tt.projectType); got != tt.expected {
				t.Errorf("GetRootForProject() = %q, want %q", got, tt.expected)
			}
		})
	}
}

func TestDomain_GetRootForType(t *testing.T) {
	tests := []struct {
		projectType string
		expected    string
	}{
		{ProjectTypeMagento, "pub"},
		{"", "pub"},
		{ProjectTypeLaravel, "public"},
		{ProjectTypeWordPress, "."},
	}
	for _, tt := range tests {
		t.Run(tt.projectType, func(t *testing.T) {
			d := Domain{Host: "x.test"}
			if got := d.GetRootForType(tt.projectType); got != tt.expected {
				t.Errorf("GetRootForType(%q) = %q, want %q", tt.projectType, got, tt.expected)
			}
			cfg := Config{Type: tt.projectType}
			if got := cfg.GetDefaultRoot(); got != tt.expected {
				t.Errorf("GetDefaultRoot() for %q = %q, want %q", tt.projectType, got, tt.expected)
			}
		})
	}
}

func TestValidProjectType(t *testing.T) {
	tests := []struct {
		value string
		valid bool
	}{
		{"", true},
		{"magento", true},
		{"laravel", true},
		{"wordpress", true},
		{"WordPress", false},
		{"symfony", false},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			if got := ValidProjectType(tt.value); got != tt.valid {
				t.Errorf("ValidProjectType(%q) = %v, want %v", tt.value, got, tt.valid)
			}
		})
	}
}

func TestConfig_DatabaseName(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		want string
	}{
		{"hyphens replaced", Config{Name: "my-store"}, "my_store"},
		{"dots kept for existing projects", Config{Name: "my.store"}, "my.store"},
		{"database_name wins", Config{Name: "my-store.qa", Database: "my_store_qa"}, "my_store_qa"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.DatabaseName(); got != tt.want {
				t.Errorf("DatabaseName() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestConfig_ValidateDatabaseName(t *testing.T) {
	base := Config{Name: "shop", PHP: "8.3", Domains: []Domain{{Host: "shop.test"}}}
	for db, wantErr := range map[string]bool{"": false, "shop_qa": false, "shop-qa": true, "shop.qa": true, "a`b": true} {
		cfg := base
		cfg.Database = db
		if err := cfg.Validate(); (err != nil) != wantErr {
			t.Errorf("database_name %q: err = %v, wantErr %v", db, err, wantErr)
		}
	}
}
