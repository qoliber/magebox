package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"qoliber/magebox/internal/config"
)

func TestValidateName(t *testing.T) {
	tests := []struct {
		name    string
		wantErr bool
	}{
		{"b2b-case", false},
		{"qa1", false},
		{"a", false},
		{"", true},
		{"B2B", true},
		{"-leading", true},
		{"trailing-", true},
		{"with.dot", true},
		{"with/slash", true},
		{strings.Repeat("a", 64), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := ValidateName(tt.name); (err != nil) != tt.wantErr {
				t.Errorf("ValidateName(%q) err = %v, wantErr %v", tt.name, err, tt.wantErr)
			}
		})
	}
}

func TestDir(t *testing.T) {
	got := Dir("/home/dev/boxes/mystore", "b2b-case")
	want := "/home/dev/boxes/mystore/.claude/worktrees/b2b-case"
	if got != want {
		t.Errorf("Dir = %q, want %q", got, want)
	}
}

func TestParsePorcelain(t *testing.T) {
	out := "worktree /boxes/mystore\nHEAD abc\nbranch refs/heads/main\n\n" +
		"worktree /boxes/mystore/.claude/worktrees/qa\nHEAD def\nbranch refs/heads/feature/qa\n\n" +
		"worktree /boxes/mystore/.claude/worktrees/old\nHEAD 123\ndetached\n\n"
	got := ParsePorcelain(out)
	want := []GitWorktree{
		{Path: "/boxes/mystore", Branch: "main"},
		{Path: "/boxes/mystore/.claude/worktrees/qa", Branch: "feature/qa"},
		{Path: "/boxes/mystore/.claude/worktrees/old", Branch: "(detached)"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParsePorcelain = %#v, want %#v", got, want)
	}
}

func TestSuffixHost(t *testing.T) {
	tests := []struct {
		host, suffix, want string
	}{
		{"shop.localhost", "b2b-case", "shop.b2b-case.localhost"},
		{"store.magento.localhost", "qa", "store.magento.qa.localhost"},
		{"www.example.com", "b2b-case", "www.example.b2b-case.com"},
		{"localhost", "b2b-case", "b2b-case.localhost"},
	}
	for _, tt := range tests {
		if got := SuffixHost(tt.host, tt.suffix); got != tt.want {
			t.Errorf("SuffixHost(%q, %q) = %q, want %q", tt.host, tt.suffix, got, tt.want)
		}
	}
}

func TestDatabaseName(t *testing.T) {
	if got := DatabaseName("my_store", "b2b-case"); got != "my_store_b2b_case" {
		t.Errorf("DatabaseName = %q, want my_store_b2b_case", got)
	}
}

// loadLocal writes a .magebox.yaml and the local config derived from it, and
// loads the merged result with the real loader.
func loadLocal(t *testing.T, src string, suffix string) *config.Config {
	t.Helper()
	out, err := LocalConfig([]byte(src), suffix)
	if err != nil {
		t.Fatalf("LocalConfig: %v", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, config.ConfigFileName), []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, config.LocalConfigFileName), out, 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadFromPath(dir)
	if err != nil {
		t.Fatalf("LoadFromPath: %v\n%s", err, out)
	}
	return cfg
}

func TestLocalConfig(t *testing.T) {
	cfg := loadLocal(t, `# project config
name: my-store
php: "8.3"
domains:
  - host: mystore.localhost
    ssl: true
  - host: admin.mystore.localhost
services:
  mysql: "8.0"
`, "b2b-case")

	if cfg.Name != "my-store.b2b-case" {
		t.Errorf("name = %q, want my-store.b2b-case", cfg.Name)
	}
	if got := cfg.DatabaseName(); got != "my_store_b2b_case" {
		t.Errorf("DatabaseName = %q, want my_store_b2b_case", got)
	}
	if len(cfg.Domains) != 2 ||
		cfg.Domains[0].Host != "mystore.b2b-case.localhost" ||
		cfg.Domains[1].Host != "admin.mystore.b2b-case.localhost" {
		t.Errorf("domains = %#v", cfg.Domains)
	}
	// Untouched fields are preserved so the worktree is a complete, valid project.
	if cfg.PHP != "8.3" || !cfg.Services.HasMySQL() {
		t.Errorf("php %q / mysql %v not preserved", cfg.PHP, cfg.Services.HasMySQL())
	}
}

func TestLocalConfigKeepsDatabaseName(t *testing.T) {
	cfg := loadLocal(t, `name: shop
database_name: legacy_db
php: "8.3"
domains:
  - host: shop.test
`, "qa")
	if got := cfg.DatabaseName(); got != "legacy_db_qa" {
		t.Errorf("DatabaseName = %q, want legacy_db_qa", got)
	}
}

func TestHostPairs(t *testing.T) {
	got := HostPairs([]string{"shop.test", "admin.shop.test", "shop.test", ""}, "qa")
	want := []HostPair{
		{Old: "admin.shop.test", New: "admin.shop.qa.test"},
		{Old: "shop.test", New: "shop.qa.test"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("HostPairs = %#v, want %#v", got, want)
	}
}

func TestCachePrefix(t *testing.T) {
	a := CachePrefix("mystore_qa")
	if len(a) != 4 || !strings.HasSuffix(a, "_") {
		t.Errorf("prefix %q: want 3 characters plus underscore", a)
	}
	if a != CachePrefix("mystore_qa") {
		t.Error("prefix must be stable for the same database")
	}
	if a == CachePrefix("mystore_b2b") {
		t.Error("prefix should differ between databases")
	}
}

func TestBaseURLs(t *testing.T) {
	noSSL := false
	tests := []struct {
		name    string
		domains []config.Domain
		want    []ScopeURL
	}{
		{
			name: "default domain and store domains",
			domains: []config.Domain{
				{Host: "shop.qa.test"},
				{Host: "shop-nl.qa.test", StoreCode: "nl_store"},
				{Host: "b2b.qa.test", StoreCode: "b2b", StoreType: "website", SSL: &noSSL},
				{Host: "www.shop.qa.test"}, // second default-scope host: first one wins
			},
			want: []ScopeURL{
				{Scope: "default", URL: "https://shop.qa.test/"},
				{Scope: "stores", Code: "nl_store", URL: "https://shop-nl.qa.test/"},
				{Scope: "websites", Code: "b2b", URL: "http://b2b.qa.test/"},
			},
		},
		{
			name: "only store domains: default scope gets the first",
			domains: []config.Domain{
				{Host: "nl.qa.test", StoreCode: "nl"},
				{Host: "de.qa.test", StoreCode: "de"},
			},
			want: []ScopeURL{
				{Scope: "default", URL: "https://nl.qa.test/"},
				{Scope: "stores", Code: "nl", URL: "https://nl.qa.test/"},
				{Scope: "stores", Code: "de", URL: "https://de.qa.test/"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := BaseURLs(tt.domains); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("BaseURLs = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestMergeClone(t *testing.T) {
	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "media")
	writeFile(t, filepath.Join(src, "catalog/product/a.jpg"), "main-a")
	writeFile(t, filepath.Join(src, "wysiwyg/.htaccess"), "main-htaccess")
	writeFile(t, filepath.Join(src, "logo.png"), "main-logo")
	// The checkout already tracks one file; it must survive.
	writeFile(t, filepath.Join(dst, "wysiwyg/.htaccess"), "tracked")

	copied, err := MergeClone(src, dst)
	if err != nil {
		t.Fatalf("MergeClone: %v", err)
	}
	if copied != 2 {
		t.Errorf("copied = %d, want 2 (catalog, logo.png)", copied)
	}
	for rel, want := range map[string]string{
		"catalog/product/a.jpg": "main-a",
		"logo.png":              "main-logo",
		"wysiwyg/.htaccess":     "tracked",
	} {
		got, err := os.ReadFile(filepath.Join(dst, rel))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q (%v), want %q", rel, got, err, want)
		}
	}

	// A second run has nothing left to copy.
	if copied, err := MergeClone(src, dst); err != nil || copied != 0 {
		t.Errorf("second run copied %d (%v), want 0", copied, err)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// gitProject creates a repository with a commit of tracked, and ignored files.
func gitProject(t *testing.T, gitignore string, tracked, ignored []string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git(t, root, "init", "-q")
	writeFile(t, filepath.Join(root, ".gitignore"), gitignore)
	for _, f := range tracked {
		writeFile(t, filepath.Join(root, f), "tracked")
	}
	git(t, root, "add", "-Af")
	git(t, root, "commit", "-qm", "init")
	for _, f := range ignored {
		writeFile(t, filepath.Join(root, f), "ignored")
	}
	return root
}

func TestDependencyPaths(t *testing.T) {
	tests := []struct {
		name      string
		magento   bool
		gitignore string
		tracked   []string
		ignored   []string
		want      []string
	}{
		{
			name:    "magento with base files ignored",
			magento: true,
			gitignore: "/vendor/*\n!/vendor/.htaccess\n/pub/media/*\n!/pub/media/.htaccess\n/pub/static/*\nnode_modules\n" +
				"/var/*\n/generated/*\n/bin/magento\n/pub/index.php\n/app/bootstrap.php\n/app/etc/env.php\n/auth.json\n" +
				"/setup/\n/.magebox.local.yaml\n/.claude/\n",
			tracked: []string{"composer.json", "vendor/.htaccess", "pub/media/.htaccess", "app/etc/config.php",
				"app/design/theme/package.json", "bin/.keep"},
			ignored: []string{"vendor/acme/a.php", "vendor/autoload.php", "pub/media/catalog/a.jpg", "pub/static/x.js",
				"node_modules/x/a.js", "app/design/theme/node_modules/y/a.js", "var/log/a.log", "generated/code/a.php",
				"bin/magento", "pub/index.php", "app/bootstrap.php", "app/etc/env.php", "auth.json", "setup/index.php",
				".magebox.local.yaml", ".claude/settings.local.json"},
			want: []string{"app/bootstrap.php", "app/design/theme/node_modules", "auth.json", "bin/magento",
				"node_modules", "pub/index.php", "pub/media", "setup", "vendor"},
		},
		{
			name:      "ignored directories holding skipped paths are split",
			magento:   true,
			gitignore: "/pub/\n/app/\n",
			tracked:   []string{"composer.json"},
			ignored:   []string{"pub/index.php", "pub/media/a.jpg", "pub/static/x.js", "app/etc/env.php", "app/etc/di.xml", "app/bootstrap.php"},
			want:      []string{"app/bootstrap.php", "app/etc/di.xml", "pub/index.php", "pub/media"},
		},
		{
			name:      "laravel keeps its database settings to itself",
			gitignore: "/vendor/\n.env\n/bootstrap/cache/*\n/public/build/\n",
			tracked:   []string{"composer.json", "bootstrap/app.php"},
			ignored:   []string{"vendor/autoload.php", ".env", "bootstrap/cache/config.php", "public/build/app.js"},
			want:      []string{"public", "vendor"},
		},
		{
			name:      "untracked files that are not ignored stay behind",
			magento:   true,
			gitignore: "/vendor/\n",
			tracked:   []string{"composer.json"},
			ignored:   []string{"vendor/autoload.php", "notes.txt"},
			want:      []string{"vendor"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := DependencyPaths(gitProject(t, tt.gitignore, tt.tracked, tt.ignored), tt.magento)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("DependencyPaths = %q, want %q", got, tt.want)
			}
		})
	}
}

// Worktrees made by other tools must not be copied into a new one.
func TestDependencyPathsSkipsOtherWorktrees(t *testing.T) {
	root := gitProject(t, "/.worktrees/\n", []string{"composer.json"}, []string{".worktrees/notes.txt"})
	git(t, root, "worktree", "add", "-q", "-b", "other", filepath.Join(root, ".worktrees", "other"))
	got, err := DependencyPaths(root, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{filepath.Join(".worktrees", "notes.txt")}; !reflect.DeepEqual(got, want) {
		t.Errorf("DependencyPaths = %q, want %q", got, want)
	}
}

func TestMergeLink(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(src, "catalog/a.jpg"), "main")
	writeFile(t, filepath.Join(src, "wysiwyg/.htaccess"), "main")
	writeFile(t, filepath.Join(src, "wysiwyg/b.jpg"), "main")
	writeFile(t, filepath.Join(dst, "wysiwyg/.htaccess"), "tracked")

	linked, err := MergeLink(src, dst)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"catalog", filepath.Join("wysiwyg", "b.jpg")}; !reflect.DeepEqual(linked, want) {
		t.Errorf("linked = %q, want %q", linked, want)
	}
	if target, err := os.Readlink(filepath.Join(dst, "catalog")); err != nil || target != filepath.Join(src, "catalog") {
		t.Errorf("catalog links to %q (%v)", target, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "wysiwyg/.htaccess")); string(got) != "tracked" {
		t.Errorf("tracked file replaced: %q", got)
	}
}

func TestCloneTree(t *testing.T) {
	src := filepath.Join(t.TempDir(), "vendor")
	writeFile(t, filepath.Join(src, "acme", "a.php"), "<?php")
	if err := os.Symlink("acme", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(t.TempDir(), "wt", "vendor")
	if err := CloneTree(src, dst); err != nil {
		t.Fatalf("CloneTree: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dst, "acme", "a.php")); err != nil || string(data) != "<?php" {
		t.Errorf("file not copied: %v %q", err, data)
	}
	if target, err := os.Readlink(filepath.Join(dst, "link")); err != nil || target != "acme" {
		t.Errorf("symlink not preserved: %v %q", err, target)
	}
}

func TestVendorMatchesLock(t *testing.T) {
	lock := `{"packages": [
		{"name": "acme/a", "version": "1.0.0", "dist": {"reference": "aaa"}},
		{"name": "acme/b", "version": "dev-main", "dist": null, "source": {"reference": "bbb"}}
	], "packages-dev": [{"name": "acme/test", "version": "2.0.0", "dist": {"reference": "ttt"}}]}`
	installedV2 := `{"packages": [
		{"name": "acme/b", "version": "dev-main", "source": {"reference": "bbb"}},
		{"name": "acme/a", "version": "1.0.0", "dist": {"reference": "aaa"}},
		{"name": "acme/test", "version": "2.0.0", "dist": {"reference": "ttt"}}
	], "dev": true}`
	noDev := `{"packages": [
		{"name": "acme/a", "version": "1.0.0", "dist": {"reference": "aaa"}},
		{"name": "acme/b", "version": "dev-main", "source": {"reference": "bbb"}}
	], "dev": false}`
	installedV1 := `[
		{"name": "acme/a", "version": "1.0.0", "dist": {"reference": "aaa"}},
		{"name": "acme/b", "version": "dev-main", "source": {"reference": "bbb"}},
		{"name": "acme/test", "version": "2.0.0", "dist": {"reference": "ttt"}}
	]`
	otherRef := strings.Replace(installedV2, `"bbb"`, `"ccc"`, 1)
	missing := `{"packages": [{"name": "acme/a", "version": "1.0.0", "dist": {"reference": "aaa"}}], "dev": true}`

	tests := []struct {
		name      string
		installed string
		autoload  bool
		want      bool
	}{
		{"composer 2 match", installedV2, true, true},
		{"installed without dev", noDev, true, true},
		{"composer 1 match", installedV1, true, true},
		{"other commit of a dev branch", otherRef, true, false},
		{"package missing", missing, true, false},
		{"no autoload.php", installedV2, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "composer.lock"), lock)
			writeFile(t, filepath.Join(dir, "vendor/composer/installed.json"), tt.installed)
			if tt.autoload {
				writeFile(t, filepath.Join(dir, "vendor/autoload.php"), "<?php")
			}
			if got := VendorMatchesLock(dir); got != tt.want {
				t.Errorf("VendorMatchesLock = %v, want %v", got, tt.want)
			}
		})
	}

	if !VendorMatchesLock(t.TempDir()) {
		t.Error("a project without composer.lock needs no composer install")
	}
}

func TestStripPatterns(t *testing.T) {
	got, err := StripPatterns(" @sessions, mailchimp_*,")
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]string{}, StripGroups["sessions"]...), "mailchimp_*")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("StripPatterns = %#v, want %#v", got, want)
	}

	dev, err := StripPatterns("@development")
	if err != nil || len(dev) == 0 {
		t.Errorf("@development = %v, %v", dev, err)
	}
	if _, err := StripPatterns("@nope"); err == nil {
		t.Error("unknown group accepted")
	}
	if _, err := StripPatterns("bad[pattern"); err == nil {
		t.Error("invalid pattern accepted")
	}
	if p, err := StripPatterns(""); err != nil || len(p) != 0 {
		t.Errorf("empty spec = %v, %v", p, err)
	}
}

func TestMatchTables(t *testing.T) {
	tables := []string{
		"sales_order", "sales_order_item", "sales_order_status", "sales_order_status_state",
		"sales_sequence_meta", "sales_invoice_grid", "sales_bestsellers_aggregated_daily",
		"quote", "quote_item", "catalog_product_entity",
	}
	patterns, err := StripPatterns("@sales,@quotes")
	if err != nil {
		t.Fatal(err)
	}
	got := MatchTables(tables, patterns)
	want := []string{
		"sales_order", "sales_order_item", "sales_invoice_grid", "sales_bestsellers_aggregated_daily",
		"quote", "quote_item",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MatchTables = %#v, want %#v", got, want)
	}
}

func TestTailBufferAndDumpCompleted(t *testing.T) {
	tail := &TailBuffer{Max: 32}
	_, _ = tail.Write([]byte(strings.Repeat("INSERT INTO x VALUES (1);\n", 100)))
	if DumpCompleted(tail.Bytes()) {
		t.Error("truncated dump reported as completed")
	}
	_, _ = tail.Write([]byte("-- Dump completed on 2026-11-20\n"))
	if len(tail.Bytes()) > 32 {
		t.Errorf("tail holds %d bytes, want at most 32", len(tail.Bytes()))
	}
	if !DumpCompleted(tail.Bytes()) {
		t.Error("completed dump not detected")
	}
}

func TestState(t *testing.T) {
	path := StatePath(t.TempDir(), "shop_qa")
	if s := LoadState(path); *s != (State{}) {
		t.Errorf("missing state file = %#v, want empty", s)
	}
	want := State{Strip: "@sales", MediaCopied: true, Fingerprint: "abc"}
	if err := want.Save(path); err != nil {
		t.Fatal(err)
	}
	if got := LoadState(path); *got != want {
		t.Errorf("LoadState = %#v, want %#v", got, want)
	}
}

func TestFingerprint(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "app/etc/config.php"), "<?php return [];")
	a := Fingerprint(dir)
	if a != Fingerprint(dir) {
		t.Error("fingerprint must be stable")
	}
	writeFile(t, filepath.Join(dir, "app/etc/config.php"), "<?php return ['modules' => []];")
	if a == Fingerprint(dir) {
		t.Error("fingerprint must change with config.php")
	}
}

// TestPatchEnv runs the env.php patch with a real PHP binary.
func TestPatchEnv(t *testing.T) {
	phpBin, err := exec.LookPath("php")
	if err != nil {
		t.Skip("php not available")
	}

	dir := t.TempDir()
	source := filepath.Join(dir, "main-env.php")
	target := filepath.Join(dir, "env.php")
	writeFile(t, source, `<?php
return [
    'crypt' => ['key' => 'secret'],
    'db' => ['connection' => ['default' => ['host' => '127.0.0.1', 'dbname' => 'mystore']]],
    'cache' => ['frontend' => [
        'default' => ['id_prefix' => 'abc_', 'backend' => 'redis'],
        'page_cache' => ['id_prefix' => 'abc_'],
    ]],
    'downloadable_domains' => ['shop.test', 'shopping.test'],
    'queue' => ['amqp' => ['host' => '127.0.0.1', 'port' => '5672', 'user' => 'guest', 'password' => 'guest']],
    'system' => ['default' => [
        'web' => [
            'unsecure' => ['base_url' => 'https://shop.test/', 'base_media_url' => 'https://cdn.shop.test/media/'],
            'cookie' => ['cookie_domain' => '.shop.test'],
        ],
        'catalog' => ['search' => ['engine' => 'opensearch', 'opensearch_index_prefix' => 'mystore']],
    ]],
];
`)

	patch := EnvPatch{
		Source:      source,
		Target:      target,
		DBName:      "mystore_qa",
		CachePrefix: "q1_",
		IndexPrefix: "mystore_qa",
		AMQPVhost:   "mystore_qa",
		Hosts:       []HostPair{{Old: "shop.test", New: "shop.qa.test"}},
		BaseURLs: []ScopeURL{
			{Scope: "default", URL: "https://shop.qa.test/"},
			{Scope: "stores", Code: "nl_store", URL: "https://nl.shop.qa.test/"},
		},
	}
	if changed, err := PatchEnv(phpBin, patch); err != nil || !changed {
		t.Fatalf("patch: changed %v, %v", changed, err)
	}
	// The same patch again leaves the file as it is.
	if changed, err := PatchEnv(phpBin, patch); err != nil || changed {
		t.Fatalf("second patch: changed %v, %v", changed, err)
	}
	// Patching the result must not change anything either.
	patch.Source = target
	if changed, err := PatchEnv(phpBin, patch); err != nil || changed {
		t.Fatalf("patch of result: changed %v, %v", changed, err)
	}

	checkPath := filepath.Join(dir, "check.php")
	writeFile(t, checkPath, `<?php
$e = include $argv[1];
$d = $e['system']['default'];
echo json_encode([
    $e['crypt']['key'],
    $e['db']['connection']['default']['dbname'],
    $e['cache']['frontend']['default']['id_prefix'],
    $e['cache']['frontend']['page_cache']['id_prefix'],
    $e['downloadable_domains'],
    $d['web']['unsecure']['base_url'],
    $d['web']['unsecure']['base_media_url'],
    $d['web']['secure']['base_static_url'],
    $d['web']['cookie']['cookie_domain'],
    $d['catalog']['search']['opensearch_index_prefix'],
    $d['web']['secure']['base_url'],
    $d['web']['secure']['base_link_url'],
    $d['admin']['url']['use_custom'],
    $e['system']['stores']['nl_store']['web']['unsecure']['base_url'],
    $e['system']['stores']['nl_store']['web']['cookie']['cookie_domain'],
    $e['queue']['amqp']['virtualhost'],
    $e['queue']['amqp']['host'],
]);
`)
	out, err := exec.Command(phpBin, checkPath, target).Output()
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	want := `["secret","mystore_qa","q1_","q1_",["shop.qa.test","shopping.test"],"https:\/\/shop.qa.test\/","","","","mystore_qa",` +
		`"https:\/\/shop.qa.test\/","{{secure_base_url}}","0","https:\/\/nl.shop.qa.test\/","","mystore_qa","127.0.0.1"]`
	if string(out) != want {
		t.Errorf("patched env.php:\n got %s\nwant %s", out, want)
	}

	if name := EnvDatabaseName(phpBin, target); name != "mystore_qa" {
		t.Errorf("EnvDatabaseName = %q, want mystore_qa", name)
	}
	if name := EnvDatabaseName(phpBin, filepath.Join(dir, "missing.php")); name != "" {
		t.Errorf("EnvDatabaseName of a missing file = %q, want empty", name)
	}
}
