package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"qoliber/magebox/internal/config"
)

func TestValidateWorktreeName(t *testing.T) {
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
			if err := validateWorktreeName(tt.name); (err != nil) != tt.wantErr {
				t.Errorf("validateWorktreeName(%q) err = %v, wantErr %v", tt.name, err, tt.wantErr)
			}
		})
	}
}

func TestWorktreeDir(t *testing.T) {
	got := worktreeDir("/home/dev/boxes/mystore", "b2b-case")
	want := "/home/dev/boxes/worktrees/mystore-b2b-case"
	if got != want {
		t.Errorf("worktreeDir = %q, want %q", got, want)
	}
}

func TestParseWorktreePorcelain(t *testing.T) {
	out := "worktree /boxes/mystore\nHEAD abc\nbranch refs/heads/main\n\n" +
		"worktree /boxes/worktrees/mystore-qa\nHEAD def\nbranch refs/heads/feature/qa\n\n" +
		"worktree /boxes/worktrees/mystore-old\nHEAD 123\ndetached\n\n"
	got := parseWorktreePorcelain(out)
	want := []gitWorktree{
		{Path: "/boxes/mystore", Branch: "main"},
		{Path: "/boxes/worktrees/mystore-qa", Branch: "feature/qa"},
		{Path: "/boxes/worktrees/mystore-old", Branch: "(detached)"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseWorktreePorcelain = %#v, want %#v", got, want)
	}
}

func TestWorktreeHostPairs(t *testing.T) {
	got := worktreeHostPairs([]string{"shop.test", "admin.shop.test", "shop.test", ""}, "qa")
	want := []hostPair{
		{Old: "admin.shop.test", New: "admin.shop.qa.test"},
		{Old: "shop.test", New: "shop.qa.test"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("worktreeHostPairs = %#v, want %#v", got, want)
	}
}

func TestWorktreeCachePrefix(t *testing.T) {
	a := worktreeCachePrefix("mystore_qa")
	if len(a) != 4 || !strings.HasSuffix(a, "_") {
		t.Errorf("prefix %q: want 3 characters plus underscore", a)
	}
	if a != worktreeCachePrefix("mystore_qa") {
		t.Error("prefix must be stable for the same database")
	}
	if a == worktreeCachePrefix("mystore_b2b") {
		t.Error("prefix should differ between databases")
	}
}

func TestWorktreeBaseURLs(t *testing.T) {
	noSSL := false
	cfg := &config.Config{Domains: []config.Domain{
		{Host: "shop.qa.test"},
		{Host: "shop-nl.qa.test", StoreCode: "nl_store"},
		{Host: "b2b.qa.test", StoreCode: "b2b", StoreType: "website", SSL: &noSSL},
		{Host: "www.shop.qa.test"}, // second default-scope host: first one wins
	}}
	got := worktreeBaseURLs(cfg)
	want := []scopeURL{
		{Scope: "default", URL: "https://shop.qa.test/"},
		{Scope: "stores", Code: "nl_store", URL: "https://shop-nl.qa.test/"},
		{Scope: "websites", Code: "b2b", URL: "http://b2b.qa.test/"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("worktreeBaseURLs = %#v, want %#v", got, want)
	}
}

func TestSQLString(t *testing.T) {
	if got := sqlString(`it's \ ok`); got != `'it\'s \\ ok'` {
		t.Errorf("sqlString = %s", got)
	}
}

func TestMergeClone(t *testing.T) {
	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "media")
	files := map[string]string{
		"catalog/product/a.jpg": "main-a",
		"wysiwyg/.htaccess":     "main-htaccess",
		"logo.png":              "main-logo",
	}
	for rel, content := range files {
		path := filepath.Join(src, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	// The checkout already tracks one file; it must survive.
	if err := os.MkdirAll(filepath.Join(dst, "wysiwyg"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "wysiwyg", ".htaccess"), []byte("tracked"), 0644); err != nil {
		t.Fatal(err)
	}

	copied, err := mergeClone(src, dst)
	if err != nil {
		t.Fatalf("mergeClone: %v", err)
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
	if copied, err := mergeClone(src, dst); err != nil || copied != 0 {
		t.Errorf("second run copied %d (%v), want 0", copied, err)
	}
}

func TestWorktreeDependencyPaths(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{
		"vendor/acme",
		"pub/media/catalog",
		"node_modules/x",
		"app/design/frontend/Acme/theme/web/tailwind/node_modules/y",
		"vendor/acme/node_modules/z",
		"var/node_modules",
	} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "auth.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}

	got := worktreeDependencyPaths(root)
	want := []string{
		"vendor",
		"auth.json",
		filepath.Join("pub", "media"),
		filepath.Join("app", "design", "frontend", "Acme", "theme", "web", "tailwind", "node_modules"),
		"node_modules",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("worktreeDependencyPaths = %#v, want %#v", got, want)
	}
}

func TestCloneTree(t *testing.T) {
	src := filepath.Join(t.TempDir(), "vendor")
	if err := os.MkdirAll(filepath.Join(src, "acme"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "acme", "a.php"), []byte("<?php"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("acme", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(t.TempDir(), "wt", "vendor")
	if err := cloneTree(src, dst); err != nil {
		t.Fatalf("cloneTree: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dst, "acme", "a.php")); err != nil || string(data) != "<?php" {
		t.Errorf("file not copied: %v %q", err, data)
	}
	if target, err := os.Readlink(filepath.Join(dst, "link")); err != nil || target != "acme" {
		t.Errorf("symlink not preserved: %v %q", err, target)
	}
}

func TestDatabaseNameForWorktreeProject(t *testing.T) {
	cfg := &config.Config{Name: "my-store.b2b-case"}
	if got := cfg.DatabaseName(); got != "my_store_b2b_case" {
		t.Errorf("DatabaseName = %q, want %q", got, "my_store_b2b_case")
	}
}

// TestEnvPatchScript runs the env.php patch with a real PHP binary.
func TestEnvPatchScript(t *testing.T) {
	phpBin, err := exec.LookPath("php")
	if err != nil {
		t.Skip("php not available")
	}

	dir := t.TempDir()
	source := filepath.Join(dir, "main-env.php")
	target := filepath.Join(dir, "env.php")
	src := `<?php
return [
    'crypt' => ['key' => 'secret'],
    'db' => ['connection' => ['default' => ['host' => '127.0.0.1', 'dbname' => 'mystore']]],
    'cache' => ['frontend' => [
        'default' => ['id_prefix' => 'abc_', 'backend' => 'redis'],
        'page_cache' => ['id_prefix' => 'abc_'],
    ]],
    'downloadable_domains' => ['shop.test', 'shopping.test'],
    'system' => ['default' => [
        'web' => [
            'unsecure' => ['base_url' => 'https://shop.test/'],
            'cookie' => ['cookie_domain' => '.shop.test'],
        ],
        'catalog' => ['search' => ['engine' => 'opensearch', 'opensearch_index_prefix' => 'mystore']],
    ]],
];
`
	if err := os.WriteFile(source, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}

	patch := envPatch{
		Source:      source,
		Target:      target,
		DBName:      "mystore_qa",
		CachePrefix: "q1_",
		IndexPrefix: "mystore_qa",
		Hosts:       []hostPair{{Old: "shop.test", New: "shop.qa.test"}},
		BaseURLs: []scopeURL{
			{Scope: "default", URL: "https://shop.qa.test/"},
			{Scope: "stores", Code: "nl_store", URL: "https://nl.shop.qa.test/"},
		},
	}
	if _, err := runPHPScript(phpBin, envPatchScript, patch); err != nil {
		t.Fatalf("patch: %v", err)
	}

	// Patch the result again: applying it twice must not change anything.
	patch.Source = target
	if _, err := runPHPScript(phpBin, envPatchScript, patch); err != nil {
		t.Fatalf("second patch: %v", err)
	}

	check := `<?php
$e = include $argv[1];
echo json_encode([
    $e['crypt']['key'],
    $e['db']['connection']['default']['dbname'],
    $e['cache']['frontend']['default']['id_prefix'],
    $e['cache']['frontend']['page_cache']['id_prefix'],
    $e['downloadable_domains'],
    $e['system']['default']['web']['unsecure']['base_url'],
    $e['system']['default']['web']['cookie']['cookie_domain'],
    $e['system']['default']['catalog']['search']['opensearch_index_prefix'],
    $e['system']['default']['web']['secure']['base_url'],
    $e['system']['default']['web']['secure']['base_link_url'],
    $e['system']['stores']['nl_store']['web']['unsecure']['base_url'],
    $e['system']['stores']['nl_store']['web']['cookie']['cookie_domain'],
]);
`
	checkPath := filepath.Join(dir, "check.php")
	if err := os.WriteFile(checkPath, []byte(check), 0644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(phpBin, checkPath, target).Output()
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	want := `["secret","mystore_qa","q1_","q1_",["shop.qa.test","shopping.test"],"https:\/\/shop.qa.test\/","","mystore_qa",` +
		`"https:\/\/shop.qa.test\/","{{secure_base_url}}","https:\/\/nl.shop.qa.test\/",""]`
	if string(out) != want {
		t.Errorf("patched env.php:\n got %s\nwant %s", out, want)
	}

	if name := envDatabaseName(phpBin, target); name != "mystore_qa" {
		t.Errorf("envDatabaseName = %q, want mystore_qa", name)
	}
}

func TestTailBufferAndDumpCompleted(t *testing.T) {
	tail := &tailBuffer{max: 32}
	_, _ = tail.Write([]byte(strings.Repeat("INSERT INTO x VALUES (1);\n", 100)))
	if dumpCompleted(tail.buf) {
		t.Error("truncated dump reported as completed")
	}
	_, _ = tail.Write([]byte("-- Dump completed on 2026-11-20\n"))
	if len(tail.buf) > 32 {
		t.Errorf("tail holds %d bytes, want at most 32", len(tail.buf))
	}
	if !dumpCompleted(tail.buf) {
		t.Error("completed dump not detected")
	}
}
