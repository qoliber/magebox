package docker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qoliber/magebox/internal/config"
	"qoliber/magebox/internal/database"
	"qoliber/magebox/internal/platform"

	"gopkg.in/yaml.v3"
)

// setupMockDockerHub starts a lightweight httptest server that mimics the Docker Hub
// tags API for the given namespace/image/version combinations. The provided tags map
// is keyed by "namespace/image:major.minor" and the value is the slice of full tags
// that the mock should return for that query. Returns a cleanup function that restores
// the original values of dockerHubAPIBase and clears resolvedTags.
func setupMockDockerHub(t *testing.T, tags map[string][]string) func() {
	t.Helper()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// URL pattern: /v2/repositories/{namespace}/{image}/tags?name={prefix}.&...
		const repoPrefix = "/v2/repositories/"
		if !strings.HasPrefix(r.URL.Path, repoPrefix) {
			http.NotFound(w, r)
			return
		}
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, repoPrefix), "/")
		if len(parts) < 3 {
			http.NotFound(w, r)
			return
		}
		namespace := parts[0]
		image := parts[1]
		prefix := strings.TrimSuffix(r.URL.Query().Get("name"), ".")
		key := namespace + "/" + image + ":" + prefix

		tagNames, ok := tags[key]
		if !ok {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"results": []interface{}{}})
			return
		}

		type tagResult struct {
			Name string `json:"name"`
		}
		results := make([]tagResult, len(tagNames))
		for i, name := range tagNames {
			results[i] = tagResult{Name: name}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"results": results})
	}))

	prevBase := dockerHubAPIBase
	dockerHubAPIBase = ts.URL

	return func() {
		ts.Close()
		dockerHubAPIBase = prevBase
		// Clear in-memory cache so other tests are not affected.
		resolvedTags.Range(func(k, _ interface{}) bool {
			resolvedTags.Delete(k)
			return true
		})
	}
}

func setupTestComposeGenerator(t *testing.T) (*ComposeGenerator, string) {
	tmpDir := t.TempDir()
	p := &platform.Platform{
		Type:    platform.Linux,
		HomeDir: tmpDir,
	}
	g := NewComposeGenerator(p)
	return g, tmpDir
}

func TestNewComposeGenerator(t *testing.T) {
	g, tmpDir := setupTestComposeGenerator(t)

	expectedDir := filepath.Join(tmpDir, ".magebox", "docker")
	if g.composeDir != expectedDir {
		t.Errorf("composeDir = %v, want %v", g.composeDir, expectedDir)
	}
}

func TestComposeGenerator_ComposeDir(t *testing.T) {
	g, tmpDir := setupTestComposeGenerator(t)

	expected := filepath.Join(tmpDir, ".magebox", "docker")
	if got := g.ComposeDir(); got != expected {
		t.Errorf("ComposeDir() = %v, want %v", got, expected)
	}
}

func TestComposeGenerator_ComposeFilePath(t *testing.T) {
	g, tmpDir := setupTestComposeGenerator(t)

	expected := filepath.Join(tmpDir, ".magebox", "docker", "docker-compose.yml")
	if got := g.ComposeFilePath(); got != expected {
		t.Errorf("ComposeFilePath() = %v, want %v", got, expected)
	}
}

func TestComposeGenerator_GenerateGlobalServices(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	configs := []*config.Config{
		{
			Name: "project1",
			Services: config.Services{
				MySQL: &config.ServiceConfig{Enabled: true, Version: "8.0"},
				Redis: &config.ServiceConfig{Enabled: true},
			},
		},
	}

	err := g.GenerateGlobalServices(configs)
	if err != nil {
		t.Fatalf("GenerateGlobalServices failed: %v", err)
	}

	// Check that compose file was created
	composeFile := g.ComposeFilePath()
	if _, err := os.Stat(composeFile); os.IsNotExist(err) {
		t.Error("Compose file should have been created")
	}

	// Read and verify content
	content, err := os.ReadFile(composeFile)
	if err != nil {
		t.Fatalf("Failed to read compose file: %v", err)
	}

	var compose ComposeConfig
	if err := yaml.Unmarshal(content, &compose); err != nil {
		t.Fatalf("Failed to parse compose file: %v", err)
	}

	// Should have MySQL 8.0 and Redis
	if _, ok := compose.Services["mysql80"]; !ok {
		t.Error("Compose should contain mysql80 service")
	}
	if _, ok := compose.Services["redis"]; !ok {
		t.Error("Compose should contain redis service")
	}
}

func TestComposeGenerator_GenerateMultipleVersions(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	configs := []*config.Config{
		{
			Name: "project1",
			Services: config.Services{
				MySQL: &config.ServiceConfig{Enabled: true, Version: "8.0"},
			},
		},
		{
			Name: "project2",
			Services: config.Services{
				MySQL: &config.ServiceConfig{Enabled: true, Version: "5.7"},
			},
		},
	}

	err := g.GenerateGlobalServices(configs)
	if err != nil {
		t.Fatalf("GenerateGlobalServices failed: %v", err)
	}

	content, err := os.ReadFile(g.ComposeFilePath())
	if err != nil {
		t.Fatalf("Failed to read compose file: %v", err)
	}

	var compose ComposeConfig
	if err := yaml.Unmarshal(content, &compose); err != nil {
		t.Fatalf("Failed to parse compose file: %v", err)
	}

	// Should have both MySQL versions
	if _, ok := compose.Services["mysql80"]; !ok {
		t.Error("Compose should contain mysql80 service")
	}
	if _, ok := compose.Services["mysql57"]; !ok {
		t.Error("Compose should contain mysql57 service")
	}
}

func TestComposeGenerator_GenerateAllServices(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	configs := []*config.Config{
		{
			Name: "fullproject",
			Services: config.Services{
				MySQL:      &config.ServiceConfig{Enabled: true, Version: "8.0"},
				Redis:      &config.ServiceConfig{Enabled: true},
				OpenSearch: &config.ServiceConfig{Enabled: true, Version: "2.12"},
				RabbitMQ:   &config.ServiceConfig{Enabled: true},
				Mailpit:    &config.ServiceConfig{Enabled: true},
			},
		},
	}

	err := g.GenerateGlobalServices(configs)
	if err != nil {
		t.Fatalf("GenerateGlobalServices failed: %v", err)
	}

	content, err := os.ReadFile(g.ComposeFilePath())
	if err != nil {
		t.Fatalf("Failed to read compose file: %v", err)
	}

	var compose ComposeConfig
	if err := yaml.Unmarshal(content, &compose); err != nil {
		t.Fatalf("Failed to parse compose file: %v", err)
	}

	expectedServices := []string{"mysql80", "redis", "opensearch", "rabbitmq", "mailpit"}
	for _, svc := range expectedServices {
		if _, ok := compose.Services[svc]; !ok {
			t.Errorf("Compose should contain %s service", svc)
		}
	}
}

func mustInstance(t *testing.T, engine, version string) database.Instance {
	t.Helper()
	inst, err := database.New(engine, version)
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

func TestComposeService_MySQL(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	svc := g.getDatabaseService(mustInstance(t, "mysql", "8.0"), "", false)

	if svc.Image != "mysql:8.0" {
		t.Errorf("Image = %v, want mysql:8.0", svc.Image)
	}
	if len(svc.Ports) != 1 || !strings.Contains(svc.Ports[0], "127.0.0.1:33080:3306") {
		t.Errorf("Ports = %v, want 33080:3306", svc.Ports)
	}
	if svc.Environment["MYSQL_ROOT_PASSWORD"] != DefaultDBRootPassword {
		t.Errorf("MYSQL_ROOT_PASSWORD should be %s", DefaultDBRootPassword)
	}
	if svc.Restart != "unless-stopped" {
		t.Error("Restart should be unless-stopped")
	}
	if svc.HealthCheck == nil {
		t.Error("HealthCheck should not be nil")
	}
}

func TestComposeService_MySQL_WithStandardPort(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	svc := g.getDatabaseService(mustInstance(t, "mysql", "8.0"), "", true)

	if len(svc.Ports) != 2 {
		t.Fatalf("Ports = %v, want 2 port mappings (version-specific + standard)", svc.Ports)
	}
	if !strings.Contains(svc.Ports[0], "127.0.0.1:33080:3306") {
		t.Errorf("Ports[0] = %v, want 33080:3306", svc.Ports[0])
	}
	if !strings.Contains(svc.Ports[1], "127.0.0.1:3306:3306") {
		t.Errorf("Ports[1] = %v, want 3306:3306", svc.Ports[1])
	}
}

func TestComposeService_MySQL_WithMemory(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	svc := g.getDatabaseService(mustInstance(t, "mysql", "8.0"), "1g", false)

	if svc.Environment["MYSQL_INNODB_BUFFER_POOL_SIZE"] != "1g" {
		t.Error("MYSQL_INNODB_BUFFER_POOL_SIZE should be 1g when memory is specified")
	}
}

func TestComposeService_MySQL_WithCustomConfig(t *testing.T) {
	g, tmpDir := setupTestComposeGenerator(t)

	// Create the custom config file
	cnfDir := filepath.Join(tmpDir, ".magebox", "docker")
	if err := os.MkdirAll(cnfDir, 0755); err != nil {
		t.Fatal(err)
	}
	cnfPath := filepath.Join(cnfDir, "mysql-custom.cnf")
	if err := os.WriteFile(cnfPath, []byte("[mysqld]\nskip-log-bin\n"), 0644); err != nil {
		t.Fatal(err)
	}

	svc := g.getDatabaseService(mustInstance(t, "mysql", "8.0"), "", false)

	if len(svc.Volumes) != 2 {
		t.Fatalf("Volumes = %v, want 2 entries (data + custom config)", svc.Volumes)
	}
	if !strings.Contains(svc.Volumes[1], "mysql-custom.cnf:/etc/mysql/conf.d/custom.cnf:ro") {
		t.Errorf("Volumes[1] = %v, want custom cnf mount", svc.Volumes[1])
	}
}

func TestComposeService_MySQL_WithoutCustomConfig(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	svc := g.getDatabaseService(mustInstance(t, "mysql", "8.0"), "", false)

	if len(svc.Volumes) != 1 {
		t.Errorf("Volumes = %v, want only data volume when no custom config exists", svc.Volumes)
	}
}

func TestComposeService_MariaDB_WithCustomConfig(t *testing.T) {
	g, tmpDir := setupTestComposeGenerator(t)

	// Create the custom config file
	cnfDir := filepath.Join(tmpDir, ".magebox", "docker")
	if err := os.MkdirAll(cnfDir, 0755); err != nil {
		t.Fatal(err)
	}
	cnfPath := filepath.Join(cnfDir, "mariadb-custom.cnf")
	if err := os.WriteFile(cnfPath, []byte("[mysqld]\nskip-log-bin\n"), 0644); err != nil {
		t.Fatal(err)
	}

	svc := g.getDatabaseService(mustInstance(t, "mariadb", "10.6"), "", false)

	if len(svc.Volumes) != 2 {
		t.Fatalf("Volumes = %v, want 2 entries (data + custom config)", svc.Volumes)
	}
	if !strings.Contains(svc.Volumes[1], "mariadb-custom.cnf:/etc/mysql/conf.d/custom.cnf:ro") {
		t.Errorf("Volumes[1] = %v, want custom cnf mount", svc.Volumes[1])
	}
}

func TestComposeService_Redis(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	svc := g.getRedisService()

	if !strings.Contains(svc.Image, "redis") {
		t.Errorf("Image = %v, should contain redis", svc.Image)
	}
	if len(svc.Ports) != 1 || svc.Ports[0] != "127.0.0.1:6379:6379" {
		t.Errorf("Ports = %v, want [127.0.0.1:6379:6379]", svc.Ports)
	}
}

func TestComposeService_OpenSearch(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	svcCfg := &config.ServiceConfig{
		Enabled: true,
		Version: "2.12",
		Memory:  "2g",
	}
	svc := g.getOpenSearchService(svcCfg)

	if !strings.Contains(svc.Image, "opensearch") {
		t.Errorf("Image = %v, should contain opensearch", svc.Image)
	}
	if svc.ContainerName != "magebox-opensearch" {
		t.Errorf("ContainerName = %v, want magebox-opensearch", svc.ContainerName)
	}
	if len(svc.Ports) != 1 || !strings.Contains(svc.Ports[0], "127.0.0.1:9200:9200") {
		t.Errorf("Ports = %v, want [127.0.0.1:9200:9200]", svc.Ports)
	}
	if svc.Environment["DISABLE_SECURITY_PLUGIN"] != "true" {
		t.Error("DISABLE_SECURITY_PLUGIN should be true")
	}
	if svc.Environment["OPENSEARCH_JAVA_OPTS"] != "-Xms2g -Xmx2g" {
		t.Errorf("OPENSEARCH_JAVA_OPTS = %v, want -Xms2g -Xmx2g", svc.Environment["OPENSEARCH_JAVA_OPTS"])
	}
	if !strings.Contains(svc.Command, "analysis-icu") {
		t.Error("Command should install analysis-icu plugin")
	}
	if !strings.Contains(svc.Command, "analysis-phonetic") {
		t.Error("Command should install analysis-phonetic plugin")
	}
}

func TestComposeService_OpenSearch_FixedPortAndVolumes(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	svcCfg := &config.ServiceConfig{
		Enabled: true,
		Version: "2.19.4",
	}
	svc := g.getOpenSearchService(svcCfg)

	// The single shared container always exposes the fixed standard port.
	if len(svc.Ports) != 1 || !strings.Contains(svc.Ports[0], "127.0.0.1:9200:9200") {
		t.Errorf("Ports = %v, want [127.0.0.1:9200:9200]", svc.Ports)
	}
	// Volumes are unversioned so all projects share the same data.
	wantVolumes := []string{
		"opensearch_data:/usr/share/opensearch/data",
		"opensearch_plugins:/usr/share/opensearch/plugins",
	}
	for i, want := range wantVolumes {
		if i >= len(svc.Volumes) || svc.Volumes[i] != want {
			t.Errorf("Volumes = %v, want %v", svc.Volumes, wantVolumes)
			break
		}
	}
}

func TestComposeService_Elasticsearch_FixedPortAndVolumes(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	// A full version passes through without a Docker Hub query. A major.minor here
	// would hit the real API and cache the unresolved fallback in resolvedTags,
	// making TestResolveElasticsearchVersion fail depending on test order.
	svcCfg := &config.ServiceConfig{
		Enabled: true,
		Version: "7.17.28",
	}
	svc := g.getElasticsearchService(svcCfg)

	// Elasticsearch uses a distinct fixed port so it can coexist with OpenSearch.
	if len(svc.Ports) != 1 || !strings.Contains(svc.Ports[0], "127.0.0.1:9500:9200") {
		t.Errorf("Ports = %v, want [127.0.0.1:9500:9200]", svc.Ports)
	}
	if svc.ContainerName != "magebox-elasticsearch" {
		t.Errorf("ContainerName = %v, want magebox-elasticsearch", svc.ContainerName)
	}
}

func TestGetOpenSearchPort(t *testing.T) {
	// All projects share one OpenSearch container on a fixed port.
	if got := GetOpenSearchPort(); got != StandardSearchPort {
		t.Errorf("GetOpenSearchPort() = %v, want %v", got, StandardSearchPort)
	}
}

func TestGetElasticsearchPort(t *testing.T) {
	// All projects share one Elasticsearch container on a fixed port,
	// distinct from OpenSearch so both can run at once.
	if got := GetElasticsearchPort(); got != StandardElasticsearchPort {
		t.Errorf("GetElasticsearchPort() = %v, want %v", got, StandardElasticsearchPort)
	}
	if StandardElasticsearchPort == StandardSearchPort {
		t.Error("Elasticsearch and OpenSearch fixed ports must differ")
	}
}

func TestResolveElasticsearchVersion(t *testing.T) {
	cleanup := setupMockDockerHub(t, map[string][]string{
		"library/elasticsearch:7":    {"7.17.27", "7.17.28", "7.6.2"},
		"library/elasticsearch:8":    {"8.17.4", "8.11.4", "8.0.0"},
		"library/elasticsearch:7.17": {"7.17.27", "7.17.28", "7.17.26"},
		"library/elasticsearch:8.11": {"8.11.3", "8.11.4", "8.11.2"},
		"library/elasticsearch:8.17": {"8.17.4", "8.17.3"},
		"library/elasticsearch:7.6":  {"7.6.2", "7.6.1"},
	})
	defer cleanup()

	tests := []struct {
		version  string
		expected string
	}{
		// major-only inputs should resolve to the latest available release in that major series
		{"7", "7.17.28"},
		{"8", "8.17.4"},
		// major.minor inputs should resolve to highest patch version
		{"7.17", "7.17.28"},
		{"8.11", "8.11.4"},
		{"8.17", "8.17.4"},
		{"7.6", "7.6.2"},
		// already full versions pass through unchanged (no Hub query)
		{"7.17.28", "7.17.28"},
		{"8.11.4", "8.11.4"},
		// unknown major.minor (not in mock) passes through unchanged
		{"9.0", "9.0"},
		{"10.5", "10.5"},
	}

	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			if got := ResolveElasticsearchVersion(tt.version); got != tt.expected {
				t.Errorf("ResolveElasticsearchVersion(%v) = %v, want %v", tt.version, got, tt.expected)
			}
		})
	}
}

func TestResolveOpenSearchVersion(t *testing.T) {
	cleanup := setupMockDockerHub(t, map[string][]string{
		"opensearchproject/opensearch:1":    {"1.3.19", "1.3.20"},
		"opensearchproject/opensearch:2":    {"2.19.1", "2.19.2", "2.5.0"},
		"opensearchproject/opensearch:3":    {"3.3.0", "3.0.0"},
		"opensearchproject/opensearch:2.19": {"2.19.1", "2.19.2", "2.19.0"},
		"opensearchproject/opensearch:1.3":  {"1.3.19", "1.3.20", "1.3.18"},
		"opensearchproject/opensearch:2.5":  {"2.5.0"},
		"opensearchproject/opensearch:3.0":  {"3.0.0"},
		"opensearchproject/opensearch:3.3":  {"3.3.0"},
	})
	defer cleanup()

	tests := []struct {
		version  string
		expected string
	}{
		// major-only inputs should resolve to the latest available release in that major series
		{"1", "1.3.20"},
		{"2", "2.19.2"},
		{"3", "3.3.0"},
		// major.minor inputs should resolve to highest patch version
		{"2.19", "2.19.2"},
		{"1.3", "1.3.20"},
		{"2.5", "2.5.0"},
		{"3.0", "3.0.0"},
		{"3.3", "3.3.0"},
		// already full versions pass through unchanged (no Hub query)
		{"2.19.4", "2.19.4"},
		{"1.3.20", "1.3.20"},
		// unknown major.minor (not in mock) passes through unchanged
		{"4.0", "4.0"},
		{"5.1", "5.1"},
	}

	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			if got := ResolveOpenSearchVersion(tt.version); got != tt.expected {
				t.Errorf("ResolveOpenSearchVersion(%v) = %v, want %v", tt.version, got, tt.expected)
			}
		})
	}
}

func TestComposeService_Elasticsearch_ImageResolvesVersion(t *testing.T) {
	cleanup := setupMockDockerHub(t, map[string][]string{
		"library/elasticsearch:7.17": {"7.17.26", "7.17.28", "7.17.27"},
	})
	defer cleanup()

	g, _ := setupTestComposeGenerator(t)

	// When user specifies major.minor only, image should use resolved full version
	svcCfg := &config.ServiceConfig{
		Enabled: true,
		Version: "7.17",
	}
	svc := g.getElasticsearchService(svcCfg)

	if svc.Image != "elasticsearch:7.17.28" {
		t.Errorf("Image = %v, want elasticsearch:7.17.28 (resolved full version)", svc.Image)
	}
	// A single shared container is used regardless of version.
	if svc.ContainerName != "magebox-elasticsearch" {
		t.Errorf("ContainerName = %v, want magebox-elasticsearch", svc.ContainerName)
	}
}

func TestComposeService_Elasticsearch_MajorVersionResolvesImageAndPort(t *testing.T) {
	cleanup := setupMockDockerHub(t, map[string][]string{
		"library/elasticsearch:7": {"7.17.26", "7.17.28", "7.6.2"},
	})
	defer cleanup()

	g, _ := setupTestComposeGenerator(t)

	svcCfg := &config.ServiceConfig{
		Enabled: true,
		Version: "7",
	}
	svc := g.getElasticsearchService(svcCfg)

	if svc.Image != "elasticsearch:7.17.28" {
		t.Errorf("Image = %v, want elasticsearch:7.17.28", svc.Image)
	}
	if len(svc.Ports) != 1 || !strings.Contains(svc.Ports[0], "127.0.0.1:9500:9200") {
		t.Errorf("Ports = %v, want [127.0.0.1:9500:9200]", svc.Ports)
	}
	if svc.ContainerName != "magebox-elasticsearch" {
		t.Errorf("ContainerName = %v, want magebox-elasticsearch", svc.ContainerName)
	}
}

func TestComposeService_OpenSearch_ImageResolvesVersion(t *testing.T) {
	cleanup := setupMockDockerHub(t, map[string][]string{
		"opensearchproject/opensearch:2.19": {"2.19.0", "2.19.2", "2.19.1"},
	})
	defer cleanup()

	g, _ := setupTestComposeGenerator(t)

	// When user specifies major.minor only, image should use resolved full version
	svcCfg := &config.ServiceConfig{
		Enabled: true,
		Version: "2.19",
	}
	svc := g.getOpenSearchService(svcCfg)

	if svc.Image != "opensearchproject/opensearch:2.19.2" {
		t.Errorf("Image = %v, want opensearchproject/opensearch:2.19.2 (resolved full version)", svc.Image)
	}
	// A single shared container is used regardless of version.
	if svc.ContainerName != "magebox-opensearch" {
		t.Errorf("ContainerName = %v, want magebox-opensearch", svc.ContainerName)
	}
}

func TestComposeService_OpenSearch_MajorVersionResolvesImageAndPort(t *testing.T) {
	cleanup := setupMockDockerHub(t, map[string][]string{
		"opensearchproject/opensearch:2": {"2.19.0", "2.19.2", "2.5.0"},
	})
	defer cleanup()

	g, _ := setupTestComposeGenerator(t)

	svcCfg := &config.ServiceConfig{
		Enabled: true,
		Version: "2",
	}
	svc := g.getOpenSearchService(svcCfg)

	if svc.Image != "opensearchproject/opensearch:2.19.2" {
		t.Errorf("Image = %v, want opensearchproject/opensearch:2.19.2", svc.Image)
	}
	if len(svc.Ports) != 1 || !strings.Contains(svc.Ports[0], "127.0.0.1:9200:9200") {
		t.Errorf("Ports = %v, want [127.0.0.1:9200:9200]", svc.Ports)
	}
	if svc.ContainerName != "magebox-opensearch" {
		t.Errorf("ContainerName = %v, want magebox-opensearch", svc.ContainerName)
	}
}

func TestResolveDockerTagVersion_FallbackOnHTTPError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer ts.Close()

	prevBase := dockerHubAPIBase
	dockerHubAPIBase = ts.URL
	defer func() {
		dockerHubAPIBase = prevBase
		resolvedTags.Range(func(k, _ interface{}) bool {
			resolvedTags.Delete(k)
			return true
		})
	}()

	// Should fall back to the input version when the Hub returns an error
	got := ResolveElasticsearchVersion("8.11")
	if got != "8.11" {
		t.Errorf("ResolveElasticsearchVersion on HTTP error = %v, want 8.11 (unchanged)", got)
	}
}

func TestCompareVersionStrings(t *testing.T) {
	tests := []struct {
		a, b string
		want int // sign only: negative, zero, positive
	}{
		{"7.17.28", "7.17.27", 1},
		{"7.17.27", "7.17.28", -1},
		{"7.17.28", "7.17.28", 0},
		{"8.0.0", "7.17.28", 1},
		{"7.17.9", "7.17.28", -1}, // numeric vs string: 9 < 28
	}
	for _, tt := range tests {
		t.Run(tt.a+"_vs_"+tt.b, func(t *testing.T) {
			got := compareVersionStrings(tt.a, tt.b)
			switch {
			case tt.want > 0 && got <= 0:
				t.Errorf("compareVersionStrings(%q, %q) = %d, want > 0", tt.a, tt.b, got)
			case tt.want < 0 && got >= 0:
				t.Errorf("compareVersionStrings(%q, %q) = %d, want < 0", tt.a, tt.b, got)
			case tt.want == 0 && got != 0:
				t.Errorf("compareVersionStrings(%q, %q) = %d, want 0", tt.a, tt.b, got)
			}
		})
	}
}

func TestComposeService_Valkey(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	svc := g.getValkeyService()

	if !strings.Contains(svc.Image, "valkey") {
		t.Errorf("Image = %v, should contain valkey", svc.Image)
	}
	if svc.ContainerName != "magebox-valkey" {
		t.Errorf("ContainerName = %v, want magebox-valkey", svc.ContainerName)
	}
	if len(svc.Ports) != 1 || svc.Ports[0] != "127.0.0.1:6379:6379" {
		t.Errorf("Ports = %v, want [127.0.0.1:6379:6379]", svc.Ports)
	}
	if svc.HealthCheck == nil {
		t.Error("HealthCheck should not be nil")
	}
	if svc.HealthCheck != nil && svc.HealthCheck.Test[1] != "valkey-cli" {
		t.Errorf("HealthCheck test = %v, should use valkey-cli", svc.HealthCheck.Test)
	}
}

func TestComposeGenerator_GenerateWithValkey(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	configs := []*config.Config{
		{
			Name: "valkeyproject",
			Services: config.Services{
				MySQL:  &config.ServiceConfig{Enabled: true, Version: "8.0"},
				Valkey: &config.ServiceConfig{Enabled: true},
			},
		},
	}

	err := g.GenerateGlobalServices(configs)
	if err != nil {
		t.Fatalf("GenerateGlobalServices failed: %v", err)
	}

	content, err := os.ReadFile(g.ComposeFilePath())
	if err != nil {
		t.Fatalf("Failed to read compose file: %v", err)
	}

	var compose ComposeConfig
	if err := yaml.Unmarshal(content, &compose); err != nil {
		t.Fatalf("Failed to parse compose file: %v", err)
	}

	// Should have Valkey, not Redis
	if _, ok := compose.Services["valkey"]; !ok {
		t.Error("Compose should contain valkey service")
	}
	if _, ok := compose.Services["redis"]; ok {
		t.Error("Compose should NOT contain redis service when valkey is configured")
	}
}

func TestComposeService_RabbitMQ(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	svc := g.getRabbitMQService()

	if !strings.Contains(svc.Image, "rabbitmq") {
		t.Errorf("Image = %v, should contain rabbitmq", svc.Image)
	}
	if len(svc.Ports) != 2 {
		t.Errorf("RabbitMQ should expose 2 ports, got %d", len(svc.Ports))
	}
}

func TestComposeService_Mailpit(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	svc := g.getMailpitService()

	if !strings.Contains(svc.Image, "mailpit") {
		t.Errorf("Image = %v, should contain mailpit", svc.Image)
	}
	if len(svc.Ports) != 2 {
		t.Errorf("Mailpit should expose 2 ports, got %d", len(svc.Ports))
	}
}

func TestNewDockerController(t *testing.T) {
	c := NewDockerController("/path/to/docker-compose.yml")

	if c.composeFile != "/path/to/docker-compose.yml" {
		t.Errorf("composeFile = %v, want /path/to/docker-compose.yml", c.composeFile)
	}
}

func TestComposeGenerator_collectRequiredServices(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	configs := []*config.Config{
		{
			Name: "project1",
			Services: config.Services{
				MySQL: &config.ServiceConfig{Enabled: true, Version: "8.0"},
				Redis: &config.ServiceConfig{Enabled: true},
			},
		},
		{
			Name: "project2",
			Services: config.Services{
				MariaDB:    &config.ServiceConfig{Enabled: true, Version: "10.6"},
				OpenSearch: &config.ServiceConfig{Enabled: true, Version: "2.19.4"},
			},
		},
	}

	rs := g.collectRequiredServices(configs)

	if _, ok := rs.databases["mysql80"]; !ok {
		t.Error("Should require MySQL 8.0")
	}
	if _, ok := rs.databases["mariadb106"]; !ok {
		t.Error("Should require MariaDB 10.6")
	}
	if !rs.redis {
		t.Error("Should require Redis")
	}
	if rs.opensearch["2.19.4"] == nil {
		t.Error("Should require OpenSearch 2.19.4")
	}
}

func TestComposeService_PhpMyAdmin(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	svc := g.getPhpMyAdminService([]string{"magebox-mysql-8.0"}, 8036)

	if svc.Image != "phpmyadmin:latest" {
		t.Errorf("Image = %v, want phpmyadmin:latest", svc.Image)
	}
	if svc.ContainerName != "magebox-phpmyadmin" {
		t.Errorf("ContainerName = %v, want magebox-phpmyadmin", svc.ContainerName)
	}
	if len(svc.Ports) != 1 || svc.Ports[0] != "127.0.0.1:8036:80" {
		t.Errorf("Ports = %v, want [127.0.0.1:8036:80]", svc.Ports)
	}
	if svc.Environment["PMA_ARBITRARY"] != "1" {
		t.Error("PMA_ARBITRARY should be 1")
	}
	if svc.Environment["PMA_HOSTS"] != "magebox-mysql-8.0" {
		t.Errorf("PMA_HOSTS = %v, want magebox-mysql-8.0", svc.Environment["PMA_HOSTS"])
	}
	if svc.Environment["PMA_USER"] != "root" {
		t.Error("PMA_USER should be root")
	}
	if svc.Environment["PMA_PASSWORD"] != DefaultDBRootPassword {
		t.Errorf("PMA_PASSWORD should be %s", DefaultDBRootPassword)
	}
	if svc.Restart != "unless-stopped" {
		t.Error("Restart should be unless-stopped")
	}
}

func TestComposeService_PhpMyAdmin_NoDBHost(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	svc := g.getPhpMyAdminService(nil, 8036)

	for _, key := range []string{"PMA_HOST", "PMA_HOSTS", "PMA_VERBOSES"} {
		if _, ok := svc.Environment[key]; ok {
			t.Errorf("%s should not be set without a database", key)
		}
	}
	if svc.Environment["PMA_ARBITRARY"] != "1" {
		t.Error("PMA_ARBITRARY should still be 1")
	}
}

func TestComposeService_PhpMyAdmin_CustomPort(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	svc := g.getPhpMyAdminService([]string{"magebox-mysql-8.0"}, 9090)

	if len(svc.Ports) != 1 || svc.Ports[0] != "127.0.0.1:9090:80" {
		t.Errorf("Ports = %v, want [127.0.0.1:9090:80]", svc.Ports)
	}
}

func TestComposeGenerator_GenerateWithPhpMyAdmin(t *testing.T) {
	g, tmpDir := setupTestComposeGenerator(t)

	// Create global config with phpMyAdmin enabled
	configDir := filepath.Join(tmpDir, ".magebox")
	os.MkdirAll(configDir, 0755)
	os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte("phpmyadmin: true\n"), 0644)

	configs := []*config.Config{
		{
			Name: "project1",
			Services: config.Services{
				MySQL: &config.ServiceConfig{Enabled: true, Version: "8.0"},
				Redis: &config.ServiceConfig{Enabled: true},
			},
		},
	}

	err := g.GenerateGlobalServices(configs)
	if err != nil {
		t.Fatalf("GenerateGlobalServices failed: %v", err)
	}

	content, err := os.ReadFile(g.ComposeFilePath())
	if err != nil {
		t.Fatalf("Failed to read compose file: %v", err)
	}

	var compose ComposeConfig
	if err := yaml.Unmarshal(content, &compose); err != nil {
		t.Fatalf("Failed to parse compose file: %v", err)
	}

	if _, ok := compose.Services["phpmyadmin"]; !ok {
		t.Error("Compose should contain phpmyadmin service when enabled in global config")
	}
}

func TestComposeGenerator_GenerateWithPhpMyAdminFromProject(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	configs := []*config.Config{
		{
			Name: "project1",
			Services: config.Services{
				MySQL:      &config.ServiceConfig{Enabled: true, Version: "8.0"},
				PhpMyAdmin: &config.ServiceConfig{Enabled: true},
			},
		},
	}

	err := g.GenerateGlobalServices(configs)
	if err != nil {
		t.Fatalf("GenerateGlobalServices failed: %v", err)
	}

	content, err := os.ReadFile(g.ComposeFilePath())
	if err != nil {
		t.Fatalf("Failed to read compose file: %v", err)
	}

	var compose ComposeConfig
	if err := yaml.Unmarshal(content, &compose); err != nil {
		t.Fatalf("Failed to parse compose file: %v", err)
	}

	if _, ok := compose.Services["phpmyadmin"]; !ok {
		t.Error("Compose should contain phpmyadmin service when enabled in project config")
	}
}

func TestComposeConfig_Networks(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	configs := []*config.Config{
		{
			Name: "project1",
			Services: config.Services{
				Redis: &config.ServiceConfig{Enabled: true},
			},
		},
	}

	err := g.GenerateGlobalServices(configs)
	if err != nil {
		t.Fatalf("GenerateGlobalServices failed: %v", err)
	}

	content, err := os.ReadFile(g.ComposeFilePath())
	if err != nil {
		t.Fatalf("Failed to read compose file: %v", err)
	}

	var compose ComposeConfig
	if err := yaml.Unmarshal(content, &compose); err != nil {
		t.Fatalf("Failed to parse compose file: %v", err)
	}

	if _, ok := compose.Networks["magebox"]; !ok {
		t.Error("Compose should have magebox network")
	}
}

func TestComposeGenerator_GenerateDefaultServices_RedisWhenEnabled(t *testing.T) {
	g, tmpDir := setupTestComposeGenerator(t)

	// Create global config with Redis enabled
	configDir := filepath.Join(tmpDir, ".magebox")
	os.MkdirAll(configDir, 0755)
	os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte("default_services:\n  mysql: \"8.0\"\n  redis: true\n"), 0644)

	globalCfg, err := config.LoadGlobalConfig(tmpDir)
	if err != nil {
		t.Fatalf("LoadGlobalConfig failed: %v", err)
	}

	if err := g.GenerateDefaultServices(globalCfg); err != nil {
		t.Fatalf("GenerateDefaultServices failed: %v", err)
	}

	content, err := os.ReadFile(g.ComposeFilePath())
	if err != nil {
		t.Fatalf("Failed to read compose file: %v", err)
	}

	var compose ComposeConfig
	if err := yaml.Unmarshal(content, &compose); err != nil {
		t.Fatalf("Failed to parse compose file: %v", err)
	}

	if _, ok := compose.Services["redis"]; !ok {
		t.Error("Compose should contain redis service when redis: true in global config")
	}
	if _, ok := compose.Services["valkey"]; ok {
		t.Error("Compose should not contain valkey service when redis: true in global config")
	}
}

func TestComposeGenerator_GenerateDefaultServices_NoRedisWhenDisabled(t *testing.T) {
	g, tmpDir := setupTestComposeGenerator(t)

	// Create global config with Redis explicitly disabled
	configDir := filepath.Join(tmpDir, ".magebox")
	os.MkdirAll(configDir, 0755)
	os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte("default_services:\n  mysql: \"8.0\"\n  redis: false\n"), 0644)

	globalCfg, err := config.LoadGlobalConfig(tmpDir)
	if err != nil {
		t.Fatalf("LoadGlobalConfig failed: %v", err)
	}

	if err := g.GenerateDefaultServices(globalCfg); err != nil {
		t.Fatalf("GenerateDefaultServices failed: %v", err)
	}

	content, err := os.ReadFile(g.ComposeFilePath())
	if err != nil {
		t.Fatalf("Failed to read compose file: %v", err)
	}

	var compose ComposeConfig
	if err := yaml.Unmarshal(content, &compose); err != nil {
		t.Fatalf("Failed to parse compose file: %v", err)
	}

	if _, ok := compose.Services["redis"]; ok {
		t.Error("Compose should not contain redis service when redis: false in global config")
	}
	if _, ok := compose.Services["valkey"]; ok {
		t.Error("Compose should not contain valkey service when neither redis nor valkey is enabled")
	}
}

func TestComposeGenerator_GenerateDefaultServices_ValkeyWhenEnabled(t *testing.T) {
	g, tmpDir := setupTestComposeGenerator(t)

	// Create global config with Valkey enabled
	configDir := filepath.Join(tmpDir, ".magebox")
	os.MkdirAll(configDir, 0755)
	os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte("default_services:\n  mysql: \"8.0\"\n  valkey: true\n"), 0644)

	globalCfg, err := config.LoadGlobalConfig(tmpDir)
	if err != nil {
		t.Fatalf("LoadGlobalConfig failed: %v", err)
	}

	if err := g.GenerateDefaultServices(globalCfg); err != nil {
		t.Fatalf("GenerateDefaultServices failed: %v", err)
	}

	content, err := os.ReadFile(g.ComposeFilePath())
	if err != nil {
		t.Fatalf("Failed to read compose file: %v", err)
	}

	var compose ComposeConfig
	if err := yaml.Unmarshal(content, &compose); err != nil {
		t.Fatalf("Failed to parse compose file: %v", err)
	}

	if _, ok := compose.Services["valkey"]; !ok {
		t.Error("Compose should contain valkey service when valkey: true in global config")
	}
	if _, ok := compose.Services["redis"]; ok {
		t.Error("Compose should not contain redis service when valkey: true in global config")
	}
}

func TestComposeGenerator_GenerateGlobalServices_NoRedisWhenNotRequired(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	// All projects have redis: false
	configs := []*config.Config{
		{
			Name: "project1",
			Services: config.Services{
				MySQL: &config.ServiceConfig{Enabled: true, Version: "8.0"},
				Redis: &config.ServiceConfig{Enabled: false},
			},
		},
		{
			Name: "project2",
			Services: config.Services{
				MySQL: &config.ServiceConfig{Enabled: true, Version: "8.0"},
			},
		},
	}

	err := g.GenerateGlobalServices(configs)
	if err != nil {
		t.Fatalf("GenerateGlobalServices failed: %v", err)
	}

	content, err := os.ReadFile(g.ComposeFilePath())
	if err != nil {
		t.Fatalf("Failed to read compose file: %v", err)
	}

	var compose ComposeConfig
	if err := yaml.Unmarshal(content, &compose); err != nil {
		t.Fatalf("Failed to parse compose file: %v", err)
	}

	if _, ok := compose.Services["redis"]; ok {
		t.Error("Compose should not contain redis service when no project requires it")
	}
	if _, ok := compose.Services["valkey"]; ok {
		t.Error("Compose should not contain valkey service when no project requires it")
	}
}

func TestSelectSearchService(t *testing.T) {
	tests := []struct {
		name           string
		requested      map[string]*config.ServiceConfig
		defaultVersion string
		wantVersion    string
		wantMemory     string
	}{
		{
			name:        "none requested",
			requested:   map[string]*config.ServiceConfig{},
			wantVersion: "",
		},
		{
			name: "single version",
			requested: map[string]*config.ServiceConfig{
				"2.19": {Enabled: true, Version: "2.19"},
			},
			wantVersion: "2.19",
		},
		{
			name: "highest wins when no default",
			requested: map[string]*config.ServiceConfig{
				"2.19": {Enabled: true, Version: "2.19"},
				"3.0":  {Enabled: true, Version: "3.0"},
				"2.5":  {Enabled: true, Version: "2.5"},
			},
			wantVersion: "3.0",
		},
		{
			name: "global default wins over highest",
			requested: map[string]*config.ServiceConfig{
				"2.19": {Enabled: true, Version: "2.19"},
				"3.0":  {Enabled: true, Version: "3.0"},
			},
			defaultVersion: "2.19",
			wantVersion:    "2.19",
		},
		{
			name: "largest requested memory provisioned",
			requested: map[string]*config.ServiceConfig{
				"2.19": {Enabled: true, Version: "2.19", Memory: "1g"},
				"3.0":  {Enabled: true, Version: "3.0", Memory: "512m"},
			},
			wantVersion: "3.0",
			wantMemory:  "1g",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			version, cfg := selectSearchService(tt.requested, tt.defaultVersion)
			if version != tt.wantVersion {
				t.Errorf("version = %q, want %q", version, tt.wantVersion)
			}
			if tt.wantVersion == "" {
				if cfg != nil {
					t.Errorf("cfg = %v, want nil", cfg)
				}
				return
			}
			if cfg == nil {
				t.Fatal("cfg = nil, want non-nil")
				return
			}
			if cfg.Version != tt.wantVersion {
				t.Errorf("cfg.Version = %q, want %q", cfg.Version, tt.wantVersion)
			}
			if cfg.Memory != tt.wantMemory {
				t.Errorf("cfg.Memory = %q, want %q", cfg.Memory, tt.wantMemory)
			}
		})
	}
}

// TestGenerateGlobalServices_SharedSearchContainer verifies that projects on
// different search versions collapse into a single shared container per engine.
func TestGenerateGlobalServices_SharedSearchContainer(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	configs := []*config.Config{
		{
			Name: "project1",
			Services: config.Services{
				OpenSearch: &config.ServiceConfig{Enabled: true, Version: "2.19"},
			},
		},
		{
			Name: "project2",
			Services: config.Services{
				OpenSearch: &config.ServiceConfig{Enabled: true, Version: "3.0"},
			},
		},
		{
			Name: "project3",
			Services: config.Services{
				Elasticsearch: &config.ServiceConfig{Enabled: true, Version: "8.11"},
			},
		},
	}

	if err := g.GenerateGlobalServices(configs); err != nil {
		t.Fatalf("GenerateGlobalServices failed: %v", err)
	}

	content, err := os.ReadFile(g.ComposeFilePath())
	if err != nil {
		t.Fatalf("Failed to read compose file: %v", err)
	}
	var compose ComposeConfig
	if err := yaml.Unmarshal(content, &compose); err != nil {
		t.Fatalf("Failed to parse compose file: %v", err)
	}

	// Exactly one shared container per engine, keyed by unversioned service name.
	searchServices := 0
	for name := range compose.Services {
		if strings.HasPrefix(name, "opensearch") || strings.HasPrefix(name, "elasticsearch") {
			searchServices++
		}
	}
	if searchServices != 2 {
		t.Errorf("got %d search services, want 2 (one opensearch, one elasticsearch)", searchServices)
	}
	os, ok := compose.Services["opensearch"]
	if !ok {
		t.Fatal("compose should contain a single 'opensearch' service")
	}
	if len(os.Ports) != 1 || !strings.Contains(os.Ports[0], "127.0.0.1:9200:9200") {
		t.Errorf("opensearch Ports = %v, want [127.0.0.1:9200:9200]", os.Ports)
	}
	// Highest requested version wins (no global default configured in test).
	if !strings.Contains(os.Image, "opensearch:3") {
		t.Errorf("opensearch Image = %v, want the highest requested (3.x) version", os.Image)
	}
	es, ok := compose.Services["elasticsearch"]
	if !ok {
		t.Fatal("compose should contain a single 'elasticsearch' service")
	}
	if len(es.Ports) != 1 || !strings.Contains(es.Ports[0], "127.0.0.1:9500:9200") {
		t.Errorf("elasticsearch Ports = %v, want [127.0.0.1:9500:9200]", es.Ports)
	}
}

// One phpMyAdmin serves every project, so it must know every database
// container. With only PMA_HOST set it shows the default server, and a project
// on another MySQL or MariaDB version opens the wrong database.
func TestComposeService_PhpMyAdminListsEveryDatabase(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)

	svc := g.getPhpMyAdminService([]string{"magebox-mysql-8.0", "magebox-mariadb-12.3"}, 8036)

	if got := svc.Environment["PMA_HOSTS"]; got != "magebox-mysql-8.0,magebox-mariadb-12.3" {
		t.Errorf("PMA_HOSTS = %q", got)
	}
	if got := svc.Environment["PMA_VERBOSES"]; got != "MySQL 8.0,MariaDB 12.3" {
		t.Errorf("PMA_VERBOSES = %q", got)
	}
	if _, ok := svc.Environment["PMA_HOST"]; ok {
		t.Error("PMA_HOST takes precedence over PMA_HOSTS in the phpMyAdmin image and must not be set")
	}
}

// The server number in a phpMyAdmin URL is the position in PMA_HOSTS, so the
// order must be stable between runs. The default goes first so server 1 stays
// the database phpMyAdmin showed before.
func TestRequiredServicesDBHosts(t *testing.T) {
	rs := &requiredServices{databases: map[string]databaseRequirement{}}
	for _, iv := range [][2]string{{"mysql", "8.4"}, {"mysql", "8.0"}, {"mariadb", "12.3"}, {"mariadb", "10.11"}, {"postgres", "18"}} {
		inst := mustInstance(t, iv[0], iv[1])
		rs.databases[inst.ServiceName()] = databaseRequirement{instance: inst}
	}

	tests := []struct {
		name           string
		defaultMySQL   string
		defaultMariaDB string
		want           []string
	}{
		{
			name:         "mysql default first",
			defaultMySQL: "8.4",
			want:         []string{"magebox-mysql-8.4", "magebox-mysql-8.0", "magebox-mariadb-10.11", "magebox-mariadb-12.3"},
		},
		{
			name:           "mariadb default first when mysql default is not used",
			defaultMySQL:   "5.7",
			defaultMariaDB: "12.3",
			want:           []string{"magebox-mariadb-12.3", "magebox-mysql-8.0", "magebox-mysql-8.4", "magebox-mariadb-10.11"},
		},
		{
			name: "no default",
			want: []string{"magebox-mysql-8.0", "magebox-mysql-8.4", "magebox-mariadb-10.11", "magebox-mariadb-12.3"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := rs.dbHosts(map[string]string{"mysql": tt.defaultMySQL, "mariadb": tt.defaultMariaDB})
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("dbHosts() = %v, want %v", got, tt.want)
			}
		})
	}
}

func generateCompose(t *testing.T, g *ComposeGenerator, globalYAML string, configs []*config.Config) ComposeConfig {
	t.Helper()
	if globalYAML != "" {
		dir := filepath.Join(g.platform.HomeDir, ".magebox")
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(globalYAML), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.GenerateGlobalServices(configs); err != nil {
		t.Fatalf("GenerateGlobalServices: %v", err)
	}
	content, err := os.ReadFile(g.ComposeFilePath())
	if err != nil {
		t.Fatal(err)
	}
	var compose ComposeConfig
	if err := yaml.Unmarshal(content, &compose); err != nil {
		t.Fatal(err)
	}
	return compose
}

func dbProject(name, engine, version, memory string) *config.Config {
	cfg := &config.Config{Name: name, Type: config.ProjectTypeLaravel}
	s := &config.ServiceConfig{Enabled: true, Version: version, Memory: memory}
	switch engine {
	case "mysql":
		cfg.Services.MySQL = s
	case "mariadb":
		cfg.Services.MariaDB = s
	case "postgres":
		cfg.Services.Postgres = s
	}
	return cfg
}

// The standard port goes to an engine's default version, MySQL's before
// MariaDB's, and MariaDB's only when no MySQL container runs at all. This is
// the rule MageBox has always had; PostgreSQL has its own standard port.
func TestComposeGenerator_StandardDatabasePorts(t *testing.T) {
	tests := []struct {
		name     string
		global   string
		projects []*config.Config
		want     map[string][]string // service -> ports
	}{
		{
			name:     "mysql default gets 3306",
			projects: []*config.Config{dbProject("a", "mysql", "8.0", ""), dbProject("b", "mysql", "8.4", "")},
			want:     map[string][]string{"mysql80": {"127.0.0.1:33080:3306", "127.0.0.1:3306:3306"}, "mysql84": {"127.0.0.1:33084:3306"}},
		},
		{
			name:     "mariadb default waits while any mysql runs",
			global:   "default_services:\n  mysql: \"8.0\"\n  mariadb: \"10.6\"\n",
			projects: []*config.Config{dbProject("a", "mysql", "8.4", ""), dbProject("b", "mariadb", "10.6", "")},
			want:     map[string][]string{"mysql84": {"127.0.0.1:33084:3306"}, "mariadb106": {"127.0.0.1:33106:3306"}},
		},
		{
			name:     "mariadb default gets 3306 without mysql",
			global:   "default_services:\n  mariadb: \"10.6\"\n",
			projects: []*config.Config{dbProject("b", "mariadb", "10.6", "")},
			want:     map[string][]string{"mariadb106": {"127.0.0.1:33106:3306", "127.0.0.1:3306:3306"}},
		},
		{
			name:     "postgres default gets 5432 next to mysql's 3306",
			global:   "default_services:\n  mysql: \"8.0\"\n  postgres: \"18\"\n",
			projects: []*config.Config{dbProject("a", "mysql", "8.0", ""), dbProject("p", "postgres", "18", ""), dbProject("q", "postgres", "17", "")},
			want: map[string][]string{
				"mysql80":    {"127.0.0.1:33080:3306", "127.0.0.1:3306:3306"},
				"postgres18": {"127.0.0.1:54318:5432", "127.0.0.1:5432:5432"},
				"postgres17": {"127.0.0.1:54317:5432"},
			},
		},
		{
			name:     "postgres without a default gets no standard port",
			projects: []*config.Config{dbProject("p", "postgres", "18", "")},
			want:     map[string][]string{"postgres18": {"127.0.0.1:54318:5432"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, _ := setupTestComposeGenerator(t)
			compose := generateCompose(t, g, tt.global, tt.projects)
			for service, wantPorts := range tt.want {
				svc, ok := compose.Services[service]
				if !ok {
					t.Fatalf("no %s service", service)
				}
				if strings.Join(svc.Ports, ",") != strings.Join(wantPorts, ",") {
					t.Errorf("%s ports = %v, want %v", service, svc.Ports, wantPorts)
				}
			}
		})
	}
}

func TestComposeGenerator_PostgresService(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)
	compose := generateCompose(t, g, "", []*config.Config{
		dbProject("a", "postgres", "18", "512m"),
		dbProject("b", "postgres", "18", "1g"),
		dbProject("c", "postgres", "17", ""),
	})

	pg18 := compose.Services["postgres18"]
	if pg18.ContainerName != "magebox-postgres-18" || pg18.Image != "postgres:18" {
		t.Errorf("postgres18 = %s from %s", pg18.ContainerName, pg18.Image)
	}
	if got := strings.Join(pg18.Volumes, ","); got != "postgres18_data:/var/lib/postgresql" {
		t.Errorf("postgres18 volumes = %s", got)
	}
	// Projects sharing a container get the largest memory any of them asks for
	if pg18.Command != "postgres -c shared_buffers=1GB" {
		t.Errorf("postgres18 command = %q", pg18.Command)
	}
	if pg18.Environment["POSTGRES_USER"] != "root" || pg18.Environment["POSTGRES_PASSWORD"] != DefaultDBRootPassword {
		t.Errorf("postgres18 env = %v", pg18.Environment)
	}
	if pg18.HealthCheck == nil || pg18.HealthCheck.Test[1] != "pg_isready" {
		t.Errorf("postgres18 health check = %+v", pg18.HealthCheck)
	}

	pg17 := compose.Services["postgres17"]
	if got := strings.Join(pg17.Volumes, ","); got != "postgres17_data:/var/lib/postgresql/data" {
		t.Errorf("postgres17 volumes = %s", got)
	}
	if pg17.Command != "" {
		t.Errorf("postgres17 command = %q, want none without memory", pg17.Command)
	}
	for _, v := range []string{"postgres18_data", "postgres17_data"} {
		if _, ok := compose.Volumes[v]; !ok {
			t.Errorf("volume %s missing", v)
		}
	}
	if _, ok := compose.Services["phpmyadmin"]; ok {
		t.Error("phpMyAdmin is not enabled and must not be added")
	}
}

// A project whose database setting is invalid cannot pass validation; if one
// reaches the generator anyway it must not take the other projects down.
func TestComposeGenerator_SkipsInvalidDatabase(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)
	broken := &config.Config{Name: "broken", Services: config.Services{
		MySQL:   &config.ServiceConfig{Enabled: true, Version: "8.0"},
		MariaDB: &config.ServiceConfig{Enabled: true, Version: "10.6"},
	}}
	compose := generateCompose(t, g, "", []*config.Config{broken, dbProject("ok", "mysql", "8.4", "")})
	if _, ok := compose.Services["mysql84"]; !ok {
		t.Error("the valid project's database is missing")
	}
	if _, ok := compose.Services["mariadb106"]; ok {
		t.Error("the invalid project's databases must be skipped")
	}
}

func TestComposeGenerator_GenerateDefaultServices_Postgres(t *testing.T) {
	g, _ := setupTestComposeGenerator(t)
	globalCfg := config.DefaultGlobalConfig()
	globalCfg.DefaultServices.Postgres = "18"
	if err := g.GenerateDefaultServices(globalCfg); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(g.ComposeFilePath())
	if err != nil {
		t.Fatal(err)
	}
	var compose ComposeConfig
	if err := yaml.Unmarshal(content, &compose); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(compose.Services["mysql80"].Ports, ","); got != "127.0.0.1:33080:3306,127.0.0.1:3306:3306" {
		t.Errorf("mysql80 ports = %s", got)
	}
	if got := strings.Join(compose.Services["postgres18"].Ports, ","); got != "127.0.0.1:54318:5432,127.0.0.1:5432:5432" {
		t.Errorf("postgres18 ports = %s", got)
	}
}
