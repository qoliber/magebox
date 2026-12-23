package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigValidatesNameAndPHP(t *testing.T) {
	tests := []struct {
		name      string
		project   string
		php       string
		wantField string
	}{
		{"plain", "mystore", "8.3", ""},
		{"all allowed characters", "My_store-2.shop", "8.3", ""},
		{"leading underscore", "_store", "8.3", ""},
		{"php without dot", "mystore", "83", ""},
		{"php with prefix", "mystore", "php8.3", ""},
		{"php with patch version", "mystore", "8.3.12", ""},
		{"connection string", "host=evil.example dbname=x", "8.3", "name"},
		{"connection uri", "postgresql://evil.example/x", "8.3", "name"},
		{"option", "--file=x", "8.3", "name"},
		{"path traversal in name", "../../evil", "8.3", "name"},
		{"space", "my store", "8.3", "name"},
		{"newline", "mystore\n", "8.3", "name"},
		{"path traversal in php", "mystore", "8.3/../../../../tmp/evil", "php"},
		{"glob in php", "mystore", "8.*", "php"},
		{"dots only", "mystore", "..", "php"},
		{"php newline", "mystore", "8.3\n", "php"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := Config{Name: tt.project, PHP: tt.php, Domains: []Domain{{Host: "mystore.test"}}}
			err := c.Validate()
			if tt.wantField == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			ve, ok := err.(*ValidationError)
			if !ok || ve.Field != tt.wantField {
				t.Fatalf("Validate() = %v, want a %s error", err, tt.wantField)
			}
		})
	}
}

// A local override must not bypass validation of the project's own config.
func TestLoadValidatesLocalPHP(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		ConfigFileName:      "name: mystore\nphp: \"8.3\"\ndomains:\n  - host: mystore.test\n",
		LocalConfigFileName: "php: \"8.3/../../evil\"\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := LoadFromPath(dir); err == nil {
		t.Fatal("LoadFromPath() accepted an invalid PHP version from the local config")
	}
}

func TestProjectNameFrom(t *testing.T) {
	tests := map[string]string{
		"mystore":       "mystore",
		"my.store-2_nl": "my.store-2_nl",
		"My Store":      "My-Store",
		"shop (copy)":   "shop-copy",
		".hidden":       "hidden",
		"--x--":         "x",
		"café":          "caf",
		"日本":            "project",
		"":              "project",
	}
	for in, want := range tests {
		got := ProjectNameFrom(in)
		if got != want {
			t.Errorf("ProjectNameFrom(%q) = %q, want %q", in, got, want)
		}
		if !ValidProjectName(got) {
			t.Errorf("ProjectNameFrom(%q) = %q, which is not a valid name", in, got)
		}
	}
}
