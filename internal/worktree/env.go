package worktree

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"qoliber/magebox/internal/config"
)

// CachePrefix returns a stable cache id_prefix for a database name, so
// worktrees sharing Redis never read each other's cache entries.
func CachePrefix(dbName string) string {
	sum := sha1.Sum([]byte(dbName))
	return hex.EncodeToString(sum[:])[:3] + "_"
}

// IndexPrefix returns the search index prefix for a worktree database.
func IndexPrefix(dbName string) string {
	return strings.ToLower(dbName)
}

// ScopeURL is the base URL a worktree domain gets in one Magento config scope.
type ScopeURL struct {
	Scope string `json:"scope"` // "default", "websites" or "stores"
	Code  string `json:"code"`
	URL   string `json:"url"`
}

// BaseURLs returns the base URL for every domain, in the config scope the
// domain serves: its store or website when it sets a store_code, the default
// scope otherwise. The default scope (used by the admin) always gets a URL,
// the first domain's when no domain serves it. Written to env.php, these take
// precedence over any base URL in the (copied) database.
func BaseURLs(domains []config.Domain) []ScopeURL {
	seen := make(map[string]bool)
	var urls []ScopeURL
	for _, d := range domains {
		scope, code := "default", ""
		if d.StoreCode != "" {
			scope, code = "stores", d.StoreCode
			if d.GetStoreType() == "website" {
				scope = "websites"
			}
		}
		key := scope + "/" + code
		if seen[key] {
			continue
		}
		seen[key] = true
		urls = append(urls, ScopeURL{Scope: scope, Code: code, URL: domainURL(d)})
	}
	if !seen["default/"] && len(domains) > 0 {
		urls = append([]ScopeURL{{Scope: "default", URL: domainURL(domains[0])}}, urls...)
	}
	return urls
}

func domainURL(d config.Domain) string {
	scheme := "https"
	if !d.IsSSLEnabled() {
		scheme = "http"
	}
	return scheme + "://" + d.Host + "/"
}

// envPatchScript rewrites a Magento env.php for a worktree. It reads its
// parameters from the JSON file passed as the first argument.
const envPatchScript = `<?php
$args = json_decode(file_get_contents($argv[1]), true);
$env = include $args['source'];
if (!is_array($env)) {
    fwrite(STDERR, "cannot read " . $args['source'] . "\n");
    exit(1);
}
$env['db']['connection']['default']['dbname'] = $args['dbname'];
if (isset($env['cache']['frontend']) && is_array($env['cache']['frontend'])) {
    foreach ($env['cache']['frontend'] as $key => $frontend) {
        if (is_array($frontend) && array_key_exists('id_prefix', $frontend)) {
            $env['cache']['frontend'][$key]['id_prefix'] = $args['cache_prefix'];
        }
    }
}
$search = $env['system']['default']['catalog']['search'] ?? [];
$found = false;
foreach (['opensearch_index_prefix', 'elasticsearch7_index_prefix', 'elasticsearch8_index_prefix'] as $key) {
    if (array_key_exists($key, $search)) {
        $search[$key] = $args['index_prefix'];
        $found = true;
    }
}
if (!$found) {
    $search['opensearch_index_prefix'] = $args['index_prefix'];
}
$env['system']['default']['catalog']['search'] = $search;
// Own RabbitMQ virtual host, so queues are not shared with other projects.
if ($args['amqp_vhost'] !== '' && isset($env['queue']['amqp']) && is_array($env['queue']['amqp'])) {
    $env['queue']['amqp']['virtualhost'] = $args['amqp_vhost'];
}
// A custom admin URL in the database points to another host.
$env['system']['default']['admin']['url']['use_custom'] = '0';
foreach ($args['base_urls'] as $u) {
    if ($u['scope'] === 'default') {
        $node = &$env['system']['default'];
    } else {
        $node = &$env['system'][$u['scope']][$u['code']];
    }
    foreach (['unsecure', 'secure'] as $type) {
        $node['web'][$type]['base_url'] = $u['url'];
        $node['web'][$type]['base_link_url'] = '{{' . $type . '_base_url}}';
        // Empty: Magento derives them from base_url, instead of a CDN or
        // production URL stored in the database.
        $node['web'][$type]['base_static_url'] = '';
        $node['web'][$type]['base_media_url'] = '';
    }
    $node['web']['cookie']['cookie_domain'] = '';
    unset($node);
}
$hosts = $args['hosts'];
array_walk_recursive($env, function (&$value) use ($hosts) {
    if (!is_string($value)) {
        return;
    }
    foreach ($hosts as $pair) {
        if ($value === $pair['old'] || $value === '.' . $pair['old']) {
            $value = str_replace($pair['old'], $pair['new'], $value);
            return;
        }
        $value = preg_replace('#//' . preg_quote($pair['old'], '#') . '(?=[/:]|$)#', '//' . $pair['new'], $value);
    }
});
$out = "<?php\nreturn " . var_export($env, true) . ";\n";
if (is_file($args['target']) && file_get_contents($args['target']) === $out) {
    echo "unchanged";
    exit(0);
}
if (file_put_contents($args['target'], $out) === false) {
    fwrite(STDERR, "cannot write " . $args['target'] . "\n");
    exit(1);
}
echo "written";
`

// EnvPatch holds the parameters to derive a worktree's env.php.
type EnvPatch struct {
	Source      string     `json:"source"`
	Target      string     `json:"target"`
	DBName      string     `json:"dbname"`
	CachePrefix string     `json:"cache_prefix"`
	IndexPrefix string     `json:"index_prefix"`
	AMQPVhost   string     `json:"amqp_vhost"` // empty: leave the queue config alone
	Hosts       []HostPair `json:"hosts"`
	BaseURLs    []ScopeURL `json:"base_urls"`
}

// PatchEnv writes the worktree env.php. It reports whether the file changed.
func PatchEnv(phpBin string, p EnvPatch) (bool, error) {
	out, err := runPHPScript(phpBin, envPatchScript, p)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "written", nil
}

// envDBNameScript prints the default connection's database name from env.php.
const envDBNameScript = `<?php
$args = json_decode(file_get_contents($argv[1]), true);
$env = include $args['source'];
echo is_array($env) ? ($env['db']['connection']['default']['dbname'] ?? '') : '';
`

// EnvDatabaseName reads the database name from a Magento env.php, or "".
func EnvDatabaseName(phpBin, envPath string) string {
	if _, err := os.Stat(envPath); err != nil {
		return ""
	}
	out, err := runPHPScript(phpBin, envDBNameScript, map[string]string{"source": envPath})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// runPHPScript runs a PHP script with a JSON argument file and returns its output.
func runPHPScript(phpBin, script string, arg any) (string, error) {
	dir, err := os.MkdirTemp("", "magebox-worktree-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)

	scriptPath := filepath.Join(dir, "script.php")
	argPath := filepath.Join(dir, "args.json")
	data, err := json.Marshal(arg)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(scriptPath, []byte(script), 0600); err != nil {
		return "", err
	}
	if err := os.WriteFile(argPath, data, 0600); err != nil {
		return "", err
	}

	out, err := exec.Command(phpBin, scriptPath, argPath).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
