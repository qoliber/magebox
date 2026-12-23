package nginx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"text/template"

	"qoliber/magebox/internal/config"
	"qoliber/magebox/internal/platform"
	"qoliber/magebox/internal/ssl"
)

func setupTestGenerator(t *testing.T) (*VhostGenerator, string) {
	tmpDir := t.TempDir()
	p := &platform.Platform{
		Type:    platform.Linux,
		HomeDir: tmpDir,
	}
	sslMgr := ssl.NewManager(p)
	g := NewVhostGenerator(p, sslMgr)
	return g, tmpDir
}

func TestNewVhostGenerator(t *testing.T) {
	g, tmpDir := setupTestGenerator(t)

	expectedDir := filepath.Join(tmpDir, ".magebox", "nginx", "vhosts")
	if g.vhostsDir != expectedDir {
		t.Errorf("vhostsDir = %v, want %v", g.vhostsDir, expectedDir)
	}
}

func TestVhostGenerator_VhostsDir(t *testing.T) {
	g, tmpDir := setupTestGenerator(t)

	expected := filepath.Join(tmpDir, ".magebox", "nginx", "vhosts")
	if got := g.VhostsDir(); got != expected {
		t.Errorf("VhostsDir() = %v, want %v", got, expected)
	}
}

func TestVhostGenerator_Generate(t *testing.T) {
	g, tmpDir := setupTestGenerator(t)

	projectPath := filepath.Join(tmpDir, "projects", "mystore")
	cfg := &config.Config{
		Name: "mystore",
		Domains: []config.Domain{
			{Host: "mystore.test", Root: "pub"},
		},
		PHP: "8.2",
	}

	err := g.Generate(cfg, projectPath)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	// Check that vhost file was created
	vhostFile := filepath.Join(g.vhostsDir, "mystore-mystore.test.conf")
	if _, err := os.Stat(vhostFile); os.IsNotExist(err) {
		t.Error("Vhost file should have been created")
	}

	// Read and verify content
	content, err := os.ReadFile(vhostFile)
	if err != nil {
		t.Fatalf("Failed to read vhost file: %v", err)
	}

	contentStr := string(content)

	// Verify essential parts are present (upstream is now in separate file)
	checks := []string{
		"server_name mystore.test",
		"fastcgi_backend_mystore",
		projectPath + "/pub",
	}

	// Also check that upstream file was created
	upstreamFile := filepath.Join(g.vhostsDir, "mystore-upstream.conf")
	if _, err := os.Stat(upstreamFile); os.IsNotExist(err) {
		t.Error("Upstream file should have been created")
	}

	// Verify upstream file contains socket path
	upstreamContent, err := os.ReadFile(upstreamFile)
	if err != nil {
		t.Fatalf("Failed to read upstream file: %v", err)
	}
	if !strings.Contains(string(upstreamContent), ".sock") {
		t.Error("Upstream content should contain socket path")
	}

	for _, check := range checks {
		if !strings.Contains(contentStr, check) {
			t.Errorf("Vhost content should contain %q", check)
		}
	}
}

func TestVhostGenerator_GenerateMultipleDomains(t *testing.T) {
	g, tmpDir := setupTestGenerator(t)

	projectPath := filepath.Join(tmpDir, "projects", "mystore")
	cfg := &config.Config{
		Name: "mystore",
		Domains: []config.Domain{
			{Host: "mystore.test"},
			{Host: "api.mystore.test"},
		},
		PHP: "8.2",
	}

	err := g.Generate(cfg, projectPath)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	// Check that both vhost files were created
	files := []string{
		filepath.Join(g.vhostsDir, "mystore-mystore.test.conf"),
		filepath.Join(g.vhostsDir, "mystore-api.mystore.test.conf"),
	}

	for _, file := range files {
		if _, err := os.Stat(file); os.IsNotExist(err) {
			t.Errorf("Vhost file %s should have been created", file)
		}
	}
}

func TestVhostGenerator_Remove(t *testing.T) {
	g, tmpDir := setupTestGenerator(t)

	projectPath := filepath.Join(tmpDir, "projects", "mystore")
	cfg := &config.Config{
		Name: "mystore",
		Domains: []config.Domain{
			{Host: "mystore.test"},
			{Host: "api.mystore.test"},
		},
		PHP: "8.2",
	}

	// Generate vhosts first
	if err := g.Generate(cfg, projectPath); err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	// Remove them
	if err := g.Remove("mystore"); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}

	// Verify they're gone
	files, err := g.ListVhosts()
	if err != nil {
		t.Fatalf("ListVhosts failed: %v", err)
	}

	for _, file := range files {
		if strings.Contains(file, "mystore") {
			t.Errorf("Vhost file %s should have been removed", file)
		}
	}
}

func TestVhostGenerator_ListVhosts(t *testing.T) {
	g, _ := setupTestGenerator(t)

	// Create vhosts directory and some files
	if err := os.MkdirAll(g.vhostsDir, 0755); err != nil {
		t.Fatalf("Failed to create vhosts dir: %v", err)
	}

	files := []string{"project1-domain.test.conf", "project2-other.test.conf"}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(g.vhostsDir, f), []byte("test"), 0644); err != nil {
			t.Fatalf("Failed to create test file: %v", err)
		}
	}

	vhosts, err := g.ListVhosts()
	if err != nil {
		t.Fatalf("ListVhosts failed: %v", err)
	}

	if len(vhosts) != 2 {
		t.Errorf("ListVhosts returned %d files, want 2", len(vhosts))
	}
}

func TestVhostGenerator_GetIncludeDirective(t *testing.T) {
	g, tmpDir := setupTestGenerator(t)

	expected := "include " + filepath.Join(tmpDir, ".magebox", "nginx", "vhosts") + "/*.conf;"
	if got := g.GetIncludeDirective(); got != expected {
		t.Errorf("GetIncludeDirective() = %v, want %v", got, expected)
	}
}

func TestVhostGenerator_getPHPSocketPath(t *testing.T) {
	g, tmpDir := setupTestGenerator(t)

	expected := filepath.Join(tmpDir, ".magebox", "run", "mystore-php8.2.sock")
	if got := g.getPHPSocketPath("mystore", "8.2"); got != expected {
		t.Errorf("getPHPSocketPath() = %v, want %v", got, expected)
	}
}

func TestRenderVhost_SSLEnabled(t *testing.T) {
	g, tmpDir := setupTestGenerator(t)

	cfg := VhostConfig{
		ProjectName:   "mystore",
		Domain:        "mystore.test",
		DocumentRoot:  "/var/www/mystore/pub",
		PHPVersion:    "8.2",
		PHPSocketPath: filepath.Join(tmpDir, ".magebox", "run", "mystore-php8.2.sock"),
		SSLEnabled:    true,
		SSLCertFile:   "/path/to/cert.pem",
		SSLKeyFile:    "/path/to/key.pem",
		HTTPPort:      80,
		HTTPSPort:     443,
		EnableIPv6:    true,
	}

	content, err := g.renderVhost(cfg)
	if err != nil {
		t.Fatalf("renderVhost failed: %v", err)
	}

	// Should contain SSL configuration (Linux uses port 443)
	checks := []string{
		"listen 443 ssl",
		"listen [::]:443 ssl http2",
		"listen [::]:80",
		"ssl_certificate /path/to/cert.pem",
		"ssl_certificate_key /path/to/key.pem",
		"return 301 https://",
	}

	for _, check := range checks {
		if !strings.Contains(content, check) {
			t.Errorf("SSL vhost should contain %q", check)
		}
	}
}

func TestRenderVhost_SSLEnabled_NoIPv6(t *testing.T) {
	g, tmpDir := setupTestGenerator(t)

	cfg := VhostConfig{
		ProjectName:   "mystore",
		Domain:        "mystore.test",
		DocumentRoot:  "/var/www/mystore/pub",
		PHPVersion:    "8.2",
		PHPSocketPath: filepath.Join(tmpDir, ".magebox", "run", "mystore-php8.2.sock"),
		SSLEnabled:    true,
		SSLCertFile:   "/path/to/cert.pem",
		SSLKeyFile:    "/path/to/key.pem",
		HTTPPort:      8080,
		HTTPSPort:     8443,
		EnableIPv6:    false,
	}

	content, err := g.renderVhost(cfg)
	if err != nil {
		t.Fatalf("renderVhost failed: %v", err)
	}

	// Should NOT contain IPv6 listen directives (macOS uses port forwarding)
	if strings.Contains(content, "[::]") {
		t.Error("Vhost with EnableIPv6=false should not contain IPv6 listen directives")
	}

	// Should still contain IPv4 listen directives
	if !strings.Contains(content, "listen 8443 ssl") {
		t.Error("Vhost should contain IPv4 SSL listen directive")
	}
}

func TestRenderVhost_NoStoreCodes(t *testing.T) {
	g, tmpDir := setupTestGenerator(t)

	cfg := VhostConfig{
		ProjectName:   "mystore",
		Domain:        "mystore.test",
		DocumentRoot:  "/var/www/mystore/pub",
		PHPVersion:    "8.2",
		PHPSocketPath: filepath.Join(tmpDir, ".magebox", "run", "mystore-php8.2.sock"),
		HasStoreCodes: false,
		HTTPPort:      80,
		HTTPSPort:     443,
	}

	content, err := g.renderVhost(cfg)
	if err != nil {
		t.Fatalf("renderVhost failed: %v", err)
	}

	if strings.Contains(content, "MAGE_RUN_CODE") {
		t.Error("Vhost without store codes should not contain MAGE_RUN_CODE")
	}
	if strings.Contains(content, "MAGE_RUN_TYPE") {
		t.Error("Vhost without store codes should not contain MAGE_RUN_TYPE")
	}
	if strings.Contains(content, "set $MAGE_RUN") {
		t.Error("Vhost without store codes should not contain set $MAGE_RUN_* directives")
	}
}

func TestRenderVhost_WithStoreCodes(t *testing.T) {
	g, tmpDir := setupTestGenerator(t)

	cfg := VhostConfig{
		ProjectName:   "mystore",
		Domain:        "mystore.test",
		DocumentRoot:  "/var/www/mystore/pub",
		PHPVersion:    "8.2",
		PHPSocketPath: filepath.Join(tmpDir, ".magebox", "run", "mystore-php8.2.sock"),
		HasStoreCodes: true,
		HTTPPort:      80,
		HTTPSPort:     443,
	}

	content, err := g.renderVhost(cfg)
	if err != nil {
		t.Fatalf("renderVhost failed: %v", err)
	}

	checks := []string{
		"fastcgi_param   MAGE_RUN_CODE $MAGE_RUN_CODE if_not_empty",
		"fastcgi_param   MAGE_RUN_TYPE $MAGE_RUN_TYPE if_not_empty",
	}
	for _, check := range checks {
		if !strings.Contains(content, check) {
			t.Errorf("Vhost with store codes should contain %q", check)
		}
	}
	// map-based setup: no set directives in the server block
	if strings.Contains(content, "set $MAGE_RUN_CODE") {
		t.Error("Vhost should not use set $MAGE_RUN_CODE (handled by map block)")
	}
}

// The host map is shared by every project (see storemap_test.go). Generate must
// not write a per-project one, because nginx rejects a duplicate map variable
// and then serves no project at all.
func TestGenerateWritesNoPerProjectMap(t *testing.T) {
	g, tmpDir := setupTestGenerator(t)

	cfg := &config.Config{
		Name: "mystore",
		Domains: []config.Domain{
			{Host: "mystore.test", Root: "pub", StoreCode: "default"},
			{Host: "de.mystore.test", Root: "pub", StoreCode: "german"},
		},
		PHP: "8.2",
	}

	if err := g.Generate(cfg, filepath.Join(tmpDir, "projects", "mystore")); err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	matches, err := filepath.Glob(filepath.Join(g.vhostsDir, "*-map.conf"))
	if err != nil {
		t.Fatal(err)
	}
	for _, match := range matches {
		if filepath.Base(match) != StoreMapFile {
			t.Errorf("Generate wrote a per-project map file: %s", match)
		}
	}
}

func TestRenderVhost_SSLDisabled(t *testing.T) {
	g, tmpDir := setupTestGenerator(t)

	cfg := VhostConfig{
		ProjectName:   "mystore",
		Domain:        "mystore.test",
		DocumentRoot:  "/var/www/mystore/pub",
		PHPVersion:    "8.2",
		PHPSocketPath: filepath.Join(tmpDir, ".magebox", "run", "mystore-php8.2.sock"),
		SSLEnabled:    false,
	}

	content, err := g.renderVhost(cfg)
	if err != nil {
		t.Fatalf("renderVhost failed: %v", err)
	}

	// Should NOT contain SSL configuration
	if strings.Contains(content, "listen 443") {
		t.Error("Non-SSL vhost should not contain listen 443")
	}
	if strings.Contains(content, "ssl_certificate") {
		t.Error("Non-SSL vhost should not contain ssl_certificate")
	}
}

func TestNewController(t *testing.T) {
	p := &platform.Platform{Type: platform.Linux}
	if c := NewController(p); c == nil {
		t.Error("NewController should not return nil")
	}
}

func TestSanitizeDomain(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"mystore.test", "mystore.test"},
		{"api.mystore.test", "api.mystore.test"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			if got := sanitizeDomain(tt.input); got != tt.expected {
				t.Errorf("sanitizeDomain(%v) = %v, want %v", tt.input, got, tt.expected)
			}
		})
	}
}

func TestUpstreamTemplateValidity(t *testing.T) {
	if _, err := template.New("upstream").Parse(upstreamTemplateEmbed); err != nil {
		t.Fatalf("Upstream template parsing failed: %v", err)
	}

	// Verify template contains expected sections
	expectedSections := []string{
		"upstream fastcgi_backend_{{.ProjectName}}",
		"server unix:{{.PHPSocketPath}}",
	}

	for _, section := range expectedSections {
		if !strings.Contains(upstreamTemplateEmbed, section) {
			t.Errorf("Upstream template should contain section: %s", section)
		}
	}
}

func TestVhostTemplateValidity(t *testing.T) {
	if _, err := template.New("vhost").Parse(vhostTemplateEmbed); err != nil {
		t.Fatalf("Vhost template parsing failed: %v", err)
	}

	// Verify template contains expected sections (upstream is now in separate template)
	templateStr := vhostTemplateEmbed
	expectedSections := []string{
		"server_name {{.Domain}}",
		"root $MAGE_ROOT",
		"{{if .SSLEnabled}}",
		"ssl_certificate {{.SSLCertFile}}",
		"fastcgi_pass fastcgi_backend_{{.ProjectName}}",
		"location /static/",
		"location /media/",
	}

	for _, section := range expectedSections {
		if !strings.Contains(templateStr, section) {
			t.Errorf("Template should contain section: %s", section)
		}
	}
}

func TestRenderVhost_ProjectTemplateOverride(t *testing.T) {
	g, tmpDir := setupTestGenerator(t)

	projectPath := filepath.Join(tmpDir, "projects", "mystore")

	// Create project-level template override
	projectTmplDir := filepath.Join(projectPath, ".magebox", "templates", "nginx")
	if err := os.MkdirAll(projectTmplDir, 0755); err != nil {
		t.Fatalf("Failed to create project template dir: %v", err)
	}

	customTemplate := `# CUSTOM PROJECT TEMPLATE for {{.ProjectName}}
server {
    server_name {{.Domain}};
    root {{.DocumentRoot}};
}`
	if err := os.WriteFile(filepath.Join(projectTmplDir, "vhost.conf.tmpl"), []byte(customTemplate), 0644); err != nil {
		t.Fatalf("Failed to write custom template: %v", err)
	}

	cfg := VhostConfig{
		ProjectName:   "mystore",
		ProjectPath:   projectPath,
		Domain:        "mystore.test",
		DocumentRoot:  "/var/www/mystore/pub",
		PHPVersion:    "8.2",
		PHPSocketPath: filepath.Join(tmpDir, ".magebox", "run", "mystore-php8.2.sock"),
		HTTPPort:      80,
		HTTPSPort:     443,
	}

	content, err := g.renderVhost(cfg)
	if err != nil {
		t.Fatalf("renderVhost failed: %v", err)
	}

	// Should use the custom project template
	if !strings.Contains(content, "CUSTOM PROJECT TEMPLATE") {
		t.Error("renderVhost should use project-level template override")
	}
	if !strings.Contains(content, "server_name mystore.test") {
		t.Error("renderVhost should still render template variables")
	}
}

func TestRenderVhost_FallsBackWithoutProjectTemplate(t *testing.T) {
	g, tmpDir := setupTestGenerator(t)

	projectPath := filepath.Join(tmpDir, "projects", "mystore")
	// Do NOT create a project-level template

	cfg := VhostConfig{
		ProjectName:   "mystore",
		ProjectPath:   projectPath,
		Domain:        "mystore.test",
		DocumentRoot:  "/var/www/mystore/pub",
		PHPVersion:    "8.2",
		PHPSocketPath: filepath.Join(tmpDir, ".magebox", "run", "mystore-php8.2.sock"),
		HTTPPort:      80,
		HTTPSPort:     443,
	}

	content, err := g.renderVhost(cfg)
	if err != nil {
		t.Fatalf("renderVhost failed: %v", err)
	}

	// Should use the embedded default template (contains "MageBox generated vhost")
	if !strings.Contains(content, "MageBox generated vhost") {
		t.Error("renderVhost should fall back to default template when no project override exists")
	}
}

func TestController_addIncludeToNginxConfDarwin(t *testing.T) {
	tests := []struct {
		name           string
		initialContent string
		includeDir     string
		wantContains   []string
		wantNotContain []string
		wantErr        bool
	}{
		{
			name: "replaces include servers/* with magebox include",
			initialContent: `
http {
    include       mime.types;
    include servers/*;
}
`,
			includeDir: "/Users/testuser/.magebox/nginx/vhosts",
			wantContains: []string{
				"include /Users/testuser/.magebox/nginx/vhosts/*.conf;",
				"# MageBox vhosts",
			},
			wantNotContain: []string{
				"include servers/*;",
			},
			wantErr: false,
		},
		{
			name: "skips if already configured",
			initialContent: `
http {
    include       mime.types;
    include /Users/testuser/.magebox/nginx/vhosts/*.conf; # MageBox vhosts
}
`,
			includeDir:   "/Users/testuser/.magebox/nginx/vhosts",
			wantContains: []string{"include /Users/testuser/.magebox/nginx/vhosts/*.conf;"},
			wantErr:      false,
		},
		{
			name: "comments out servers/* if magebox already configured but servers/* still present",
			initialContent: `
http {
    include       mime.types;
    include servers/*;
    include /Users/testuser/.magebox/nginx/vhosts/*.conf; # MageBox vhosts
}
`,
			includeDir: "/Users/testuser/.magebox/nginx/vhosts",
			wantContains: []string{
				"# include servers/*;",
				"Disabled by MageBox",
			},
			wantErr: false,
		},
		{
			name: "adds to http block if no servers/* found",
			initialContent: `
http {
    include       mime.types;
    default_type  application/octet-stream;
}
`,
			includeDir: "/Users/testuser/.magebox/nginx/vhosts",
			wantContains: []string{
				"include /Users/testuser/.magebox/nginx/vhosts/*.conf;",
			},
			wantErr: false,
		},
		{
			name: "fails if no http block",
			initialContent: `
events {
    worker_connections 1024;
}
`,
			includeDir: "/Users/testuser/.magebox/nginx/vhosts",
			wantErr:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create temp directory and nginx.conf
			tmpDir := t.TempDir()
			nginxConf := filepath.Join(tmpDir, "nginx.conf")
			if err := os.WriteFile(nginxConf, []byte(tt.initialContent), 0644); err != nil {
				t.Fatalf("Failed to write test nginx.conf: %v", err)
			}

			// Create controller with custom nginx.conf path
			p := &platform.Platform{
				Type:    platform.Darwin,
				HomeDir: "/Users/testuser",
			}
			c := &Controller{platform: p}

			// Override GetNginxConfPath for testing
			includeDirective := "include " + tt.includeDir + "/*.conf;"

			// Read, modify, write manually to test the logic
			content, _ := os.ReadFile(nginxConf)

			// Check if include already exists
			if strings.Contains(string(content), includeDirective) {
				newContent := string(content)
				newContent = strings.Replace(newContent, "include servers/*;", "# include servers/*; # Disabled by MageBox (invalid: loads directories)", 1)
				if newContent != string(content) {
					os.WriteFile(nginxConf, []byte(newContent), 0644)
				}
			} else {
				newContent := string(content)
				marker := "include servers/*;"
				if strings.Contains(newContent, marker) {
					newContent = strings.Replace(newContent, marker, includeDirective+" # MageBox vhosts", 1)
				} else if strings.Contains(newContent, "http {") {
					lastBrace := strings.LastIndex(newContent, "}")
					if lastBrace > 0 {
						newContent = newContent[:lastBrace] + "    " + includeDirective + " # MageBox vhosts\n" + newContent[lastBrace:]
					} else {
						if tt.wantErr {
							return // Expected error
						}
						t.Fatal("Expected to find closing brace")
					}
				} else {
					if tt.wantErr {
						return // Expected error
					}
					t.Fatal("Expected to find http block")
				}
				os.WriteFile(nginxConf, []byte(newContent), 0644)
			}

			// Read result
			result, err := os.ReadFile(nginxConf)
			if err != nil {
				t.Fatalf("Failed to read result: %v", err)
			}

			resultStr := string(result)

			// Check expected content
			for _, want := range tt.wantContains {
				if !strings.Contains(resultStr, want) {
					t.Errorf("Result should contain %q\nGot:\n%s", want, resultStr)
				}
			}

			// Check content that should not be present
			for _, notWant := range tt.wantNotContain {
				if strings.Contains(resultStr, notWant) {
					t.Errorf("Result should NOT contain %q\nGot:\n%s", notWant, resultStr)
				}
			}

			// Verify the include path uses the correct home directory
			if !tt.wantErr && !strings.Contains(resultStr, tt.includeDir) {
				t.Errorf("Result should contain user's home directory path %q", tt.includeDir)
			}

			_ = c // Use controller to avoid unused variable warning
		})
	}
}

func TestController_addIncludeToNginxConf_Linux(t *testing.T) {
	tests := []struct {
		name           string
		initialContent string
		includeDir     string
		wantContains   []string
		wantErr        bool
	}{
		{
			name: "adds include after conf.d include",
			initialContent: `
http {
    include       /etc/nginx/mime.types;
    include /etc/nginx/conf.d/*.conf;
}
`,
			includeDir: "/home/testuser/.magebox/nginx/vhosts",
			wantContains: []string{
				"include /etc/nginx/conf.d/*.conf;",
				"include /home/testuser/.magebox/nginx/vhosts/*.conf;",
				"# MageBox vhosts",
			},
			wantErr: false,
		},
		{
			name: "skips if already configured",
			initialContent: `
http {
    include /etc/nginx/conf.d/*.conf;
    include /home/testuser/.magebox/nginx/vhosts/*.conf; # MageBox vhosts
}
`,
			includeDir: "/home/testuser/.magebox/nginx/vhosts",
			wantContains: []string{
				"include /home/testuser/.magebox/nginx/vhosts/*.conf;",
			},
			wantErr: false,
		},
		{
			name: "fails if no conf.d include",
			initialContent: `
http {
    include       /etc/nginx/mime.types;
}
`,
			includeDir: "/home/testuser/.magebox/nginx/vhosts",
			wantErr:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create temp directory and nginx.conf
			tmpDir := t.TempDir()
			nginxConf := filepath.Join(tmpDir, "nginx.conf")
			if err := os.WriteFile(nginxConf, []byte(tt.initialContent), 0644); err != nil {
				t.Fatalf("Failed to write test nginx.conf: %v", err)
			}

			includeDirective := "include " + tt.includeDir + "/*.conf;"

			// Simulate the Linux addIncludeToNginxConf logic
			content, _ := os.ReadFile(nginxConf)

			if strings.Contains(string(content), includeDirective) {
				// Already configured, skip
				return
			}

			marker := "include /etc/nginx/conf.d/*.conf;"
			if !strings.Contains(string(content), marker) {
				if tt.wantErr {
					return // Expected error
				}
				t.Fatal("Expected to find conf.d include")
			}

			newContent := strings.Replace(
				string(content),
				marker,
				marker+"\n    "+includeDirective+" # MageBox vhosts",
				1,
			)

			os.WriteFile(nginxConf, []byte(newContent), 0644)

			// Read result
			result, err := os.ReadFile(nginxConf)
			if err != nil {
				t.Fatalf("Failed to read result: %v", err)
			}

			resultStr := string(result)

			// Check expected content
			for _, want := range tt.wantContains {
				if !strings.Contains(resultStr, want) {
					t.Errorf("Result should contain %q\nGot:\n%s", want, resultStr)
				}
			}
		})
	}
}

func TestMageBoxDir_UsesCorrectHomeDir(t *testing.T) {
	tests := []struct {
		name     string
		homeDir  string
		expected string
	}{
		{
			name:     "macOS user jakub",
			homeDir:  "/Users/jakub",
			expected: "/Users/jakub/.magebox",
		},
		{
			name:     "macOS user john",
			homeDir:  "/Users/john",
			expected: "/Users/john/.magebox",
		},
		{
			name:     "Linux user developer",
			homeDir:  "/home/developer",
			expected: "/home/developer/.magebox",
		},
		{
			name:     "Linux root user",
			homeDir:  "/root",
			expected: "/root/.magebox",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &platform.Platform{HomeDir: tt.homeDir}
			got := p.MageBoxDir()
			if got != tt.expected {
				t.Errorf("MageBoxDir() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestIncludeDirective_UsesCorrectPath(t *testing.T) {
	tests := []struct {
		name     string
		homeDir  string
		expected string
	}{
		{
			name:     "macOS user",
			homeDir:  "/Users/jakub",
			expected: "include /Users/jakub/.magebox/nginx/vhosts/*.conf;",
		},
		{
			name:     "Linux user",
			homeDir:  "/home/developer",
			expected: "include /home/developer/.magebox/nginx/vhosts/*.conf;",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &platform.Platform{HomeDir: tt.homeDir}
			sslMgr := ssl.NewManager(p)
			g := NewVhostGenerator(p, sslMgr)
			got := g.GetIncludeDirective()
			if got != tt.expected {
				t.Errorf("GetIncludeDirective() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestGetVhostTemplateName(t *testing.T) {
	tests := []struct {
		projectType string
		expected    string
	}{
		{config.ProjectTypeMagento, "vhost.conf.tmpl"},
		{"", "vhost.conf.tmpl"},
		{config.ProjectTypeLaravel, "vhost-laravel.conf.tmpl"},
		{config.ProjectTypeWordPress, "vhost-wordpress.conf.tmpl"},
	}
	for _, tt := range tests {
		t.Run(tt.projectType, func(t *testing.T) {
			if got := getVhostTemplateName(tt.projectType); got != tt.expected {
				t.Errorf("getVhostTemplateName(%q) = %q, want %q", tt.projectType, got, tt.expected)
			}
		})
	}
}

func TestVhostGenerator_GenerateWordPress(t *testing.T) {
	g, tmpDir := setupTestGenerator(t)

	// A classic WordPress checkout: core in the project directory itself
	projectPath := filepath.Join(tmpDir, "projects", "myblog")
	if err := os.MkdirAll(projectPath, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectPath, "wp-load.php"), []byte("<?php\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		Name:    "myblog",
		Type:    config.ProjectTypeWordPress,
		Domains: []config.Domain{{Host: "myblog.test"}},
		PHP:     "8.3",
	}
	if err := g.Generate(cfg, projectPath); err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(g.vhostsDir, "myblog-myblog.test.conf"))
	if err != nil {
		t.Fatalf("Failed to read vhost file: %v", err)
	}
	contentStr := string(content)

	for _, want := range []string{
		"(WordPress)",
		"root " + projectPath + ";",
		"try_files $uri $uri/ /index.php$is_args$args;",
		"client_max_body_size 64m;",
		"location = /robots.txt {",
		`location ~* ^/(?:wp-content|app)/uploads/.*\.php$ {`,
		"fastcgi_pass fastcgi_backend_myblog;",
	} {
		if !strings.Contains(contentStr, want) {
			t.Errorf("WordPress vhost should contain %q", want)
		}
	}
	for _, unwanted := range []string{"MAGE_ROOT", "MAGE_RUN_CODE", "location /static/"} {
		if strings.Contains(contentStr, unwanted) {
			t.Errorf("WordPress vhost should not contain %q", unwanted)
		}
	}

	// The uploads rule must come before the PHP handler: nginx uses the first
	// regex location that matches.
	if strings.Index(contentStr, "uploads/") > strings.Index(contentStr, `location ~ \.php$`) {
		t.Error("uploads PHP deny rule must precede the PHP location")
	}
}

func TestWordPressVhostTemplateValidity(t *testing.T) {
	if _, err := template.New("vhost-wordpress").Parse(vhostWordPressTemplateEmbed); err != nil {
		t.Fatalf("WordPress vhost template parsing failed: %v", err)
	}
}
