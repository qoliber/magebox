package nginx

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"qoliber/magebox/internal/config"
)

// TestWordPressVhostServesRequests runs the generated WordPress vhost in a real
// nginx with a real PHP-FPM behind it, and checks how requests are routed. It
// is skipped when either binary is not installed, and in -short mode.
func TestWordPressVhostServesRequests(t *testing.T) {
	if testing.Short() {
		t.Skip("starts nginx and PHP-FPM")
	}
	nginxBin := findBinary("nginx")
	fpmBin := findBinary("php-fpm", "php-fpm8.5", "php-fpm8.4", "php-fpm8.3", "php-fpm8.2", "php-fpm8.1")
	if nginxBin == "" || fpmBin == "" {
		t.Skip("nginx and php-fpm are required for this test")
	}

	// A short path: unix socket paths are limited to about 100 bytes.
	dir, err := os.MkdirTemp("", "mbwp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	projectPath := filepath.Join(dir, "myblog")
	writeFiles(t, projectPath, map[string]string{
		"wp-load.php":                         "<?php\n",
		"index.php":                           `<?php echo "WP-INDEX uri=", $_SERVER["REQUEST_URI"], " https=", $_SERVER["HTTPS"] ?? "-";` + "\n",
		"wp-content/uploads/evil.php":         "<?php echo 'UPLOADED-PHP-RAN';\n",
		"app/uploads/evil.php":                "<?php echo 'UPLOADED-PHP-RAN';\n",
		"wp-content/uploads/2026/12/pic.jpg":  "image-bytes",
		"wp-content/plugins/foo/files/ok.php": "<?php echo 'PLUGIN-PHP-RAN';\n",
		"wp-admin/async-upload.php":           "<?php echo 'RECEIVED=', strlen(file_get_contents('php://input'));\n",
		".magebox.yaml":                       "name: myblog\n",
	})

	// The document root comes from the same detection magebox start uses
	domain := config.Domain{Host: "myblog.test"}
	docRoot := filepath.Join(projectPath, domain.GetRootForProject(projectPath, config.ProjectTypeWordPress))
	if docRoot != projectPath {
		t.Fatalf("document root = %s, want the project directory %s", docRoot, projectPath)
	}

	certFile, keyFile := writeSelfSignedCert(t, dir, domain.Host)
	httpPort, httpsPort := freePort(t), freePort(t)
	socket := filepath.Join(dir, "php.sock")

	g, _ := setupTestGenerator(t)
	if err := os.MkdirAll(g.vhostsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := g.generateUpstream(UpstreamConfig{ProjectName: "myblog", PHPSocketPath: socket}); err != nil {
		t.Fatal(err)
	}
	vhost, err := g.renderVhost(VhostConfig{
		ProjectName:   "myblog",
		ProjectPath:   projectPath,
		ProjectType:   config.ProjectTypeWordPress,
		Domain:        domain.Host,
		DocumentRoot:  docRoot,
		PHPVersion:    "8.3",
		PHPSocketPath: socket,
		SSLEnabled:    true,
		SSLCertFile:   certFile,
		SSLKeyFile:    keyFile,
		HTTPPort:      httpPort,
		HTTPSPort:     httpsPort,
		AccessLog:     filepath.Join(dir, "access.log"),
		ErrorLog:      filepath.Join(dir, "error.log"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(g.vhostsDir, "myblog-myblog.test.conf"), []byte(vhost), 0644); err != nil {
		t.Fatal(err)
	}

	asRoot := os.Geteuid() == 0
	startPHPFPM(t, fpmBin, dir, socket, asRoot)
	startNginx(t, nginxBin, dir, g.vhostsDir, asRoot)
	waitForPort(t, httpsPort)

	client := testClient(httpsPort, httpPort, domain.Host)
	https := "https://" + domain.Host

	tests := []struct {
		name       string
		method     string
		path       string
		body       []byte
		wantStatus int
		wantBody   string // must be in the response body
		denyBody   string // must not be in the response body
	}{
		{name: "front page", path: "/", wantStatus: 200, wantBody: "WP-INDEX uri=/ "},
		{name: "pretty permalink", path: "/2026/12/hello-world/", wantStatus: 200, wantBody: "WP-INDEX uri=/2026/12/hello-world/"},
		{name: "permalink keeps query string", path: "/shop/?orderby=price", wantStatus: 200, wantBody: "uri=/shop/?orderby=price"},
		{name: "WordPress sees HTTPS", path: "/", wantStatus: 200, wantBody: "https=on"},
		{name: "virtual robots.txt", path: "/robots.txt", wantStatus: 200, wantBody: "WP-INDEX uri=/robots.txt"},
		{name: "missing php file goes to WordPress 404", path: "/nope.php", wantStatus: 404, wantBody: "WP-INDEX"},
		{name: "static upload served", path: "/wp-content/uploads/2026/12/pic.jpg", wantStatus: 200, wantBody: "image-bytes"},
		{name: "php in uploads refused", path: "/wp-content/uploads/evil.php", wantStatus: 403, denyBody: "UPLOADED-PHP-RAN"},
		{name: "php in Bedrock uploads refused", path: "/app/uploads/evil.php", wantStatus: 403, denyBody: "UPLOADED-PHP-RAN"},
		{name: "plugin php still runs", path: "/wp-content/plugins/foo/files/ok.php", wantStatus: 200, wantBody: "PLUGIN-PHP-RAN"},
		{name: "magebox config hidden", path: "/.magebox.yaml", wantStatus: 403, denyBody: "name: myblog"},
		{name: "5 MB media upload accepted", method: "POST", path: "/wp-admin/async-upload.php", body: bytes.Repeat([]byte("x"), 5<<20), wantStatus: 200, wantBody: fmt.Sprintf("RECEIVED=%d", 5<<20)},
		{name: "upload over the limit refused", method: "POST", path: "/", body: bytes.Repeat([]byte("x"), 65<<20), wantStatus: 413},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			method := tt.method
			if method == "" {
				method = "GET"
			}
			var body io.Reader
			if tt.body != nil {
				body = bytes.NewReader(tt.body)
			}
			req, err := http.NewRequest(method, https+tt.path, body)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("%s %s: %v", method, tt.path, err)
			}
			defer resp.Body.Close()
			got, _ := io.ReadAll(resp.Body)

			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d, body: %.200s", resp.StatusCode, tt.wantStatus, got)
			}
			if tt.wantBody != "" && !strings.Contains(string(got), tt.wantBody) {
				t.Errorf("body should contain %q, got: %.200s", tt.wantBody, got)
			}
			if tt.denyBody != "" && strings.Contains(string(got), tt.denyBody) {
				t.Errorf("body must not contain %q", tt.denyBody)
			}
		})
	}

	t.Run("http redirects to https", func(t *testing.T) {
		resp, err := client.Get("http://" + domain.Host + "/2026/12/hello-world/")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusMovedPermanently {
			t.Fatalf("status = %d, want 301", resp.StatusCode)
		}
		if loc := resp.Header.Get("Location"); loc != "https://myblog.test/2026/12/hello-world/" {
			t.Errorf("Location = %q", loc)
		}
	})
}

// findBinary returns the first of names found on PATH or in the usual sbin
// directories, which are often missing from PATH for regular users.
func findBinary(names ...string) string {
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
		for _, d := range []string{"/usr/sbin", "/usr/local/sbin", "/opt/homebrew/sbin", "/opt/homebrew/bin", "/usr/local/bin"} {
			p := filepath.Join(d, name)
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				return p
			}
		}
	}
	return ""
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func writeSelfSignedCert(t *testing.T, dir, host string) (certFile, keyFile string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certFile = filepath.Join(dir, "cert.pem")
	keyFile = filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func startPHPFPM(t *testing.T, bin, dir, socket string, asRoot bool) {
	t.Helper()
	pool := ""
	if asRoot {
		pool = "user = root\ngroup = root\n"
	}
	conf := fmt.Sprintf(`[global]
error_log = %s/fpm.log
daemonize = no

[www]
%slisten = %s
pm = static
pm.max_children = 2
php_value[post_max_size] = 64M
php_value[upload_max_filesize] = 64M
`, dir, pool, socket)
	confFile := filepath.Join(dir, "php-fpm.conf")
	if err := os.WriteFile(confFile, []byte(conf), 0644); err != nil {
		t.Fatal(err)
	}
	args := []string{"--nodaemonize", "--fpm-config", confFile, "--prefix", dir}
	if asRoot {
		args = append(args, "--allow-to-run-as-root")
	}
	startProcess(t, bin, args, filepath.Join(dir, "fpm.log"))

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if conn, err := net.Dial("unix", socket); err == nil {
			conn.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	log, _ := os.ReadFile(filepath.Join(dir, "fpm.log"))
	t.Fatalf("PHP-FPM did not start listening on %s: %s", socket, log)
}

func startNginx(t *testing.T, bin, dir, vhostsDir string, asRoot bool) {
	t.Helper()
	userLine := ""
	if asRoot {
		if u, err := user.Current(); err == nil {
			userLine = "user " + u.Username + ";\n"
		}
	}
	// fastcgi_params as nginx ships it, so the test does not depend on where
	// the distribution keeps its copy. The vhost includes it relative to this
	// configuration file.
	fastcgiParams := `fastcgi_param QUERY_STRING $query_string;
fastcgi_param REQUEST_METHOD $request_method;
fastcgi_param CONTENT_TYPE $content_type;
fastcgi_param CONTENT_LENGTH $content_length;
fastcgi_param SCRIPT_NAME $fastcgi_script_name;
fastcgi_param REQUEST_URI $request_uri;
fastcgi_param DOCUMENT_URI $document_uri;
fastcgi_param DOCUMENT_ROOT $document_root;
fastcgi_param SERVER_PROTOCOL $server_protocol;
fastcgi_param REQUEST_SCHEME $scheme;
fastcgi_param HTTPS $https if_not_empty;
fastcgi_param GATEWAY_INTERFACE CGI/1.1;
fastcgi_param SERVER_SOFTWARE nginx/$nginx_version;
fastcgi_param REMOTE_ADDR $remote_addr;
fastcgi_param REMOTE_PORT $remote_port;
fastcgi_param SERVER_ADDR $server_addr;
fastcgi_param SERVER_PORT $server_port;
fastcgi_param SERVER_NAME $server_name;
fastcgi_param REDIRECT_STATUS 200;
`
	if err := os.WriteFile(filepath.Join(dir, "fastcgi_params"), []byte(fastcgiParams), 0644); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, "tmp")
	conf := fmt.Sprintf(`%sdaemon off;
pid %[2]s/nginx.pid;
error_log %[2]s/nginx-error.log;
events {}
http {
    client_body_temp_path %[3]s;
    proxy_temp_path %[3]s;
    fastcgi_temp_path %[3]s;
    uwsgi_temp_path %[3]s;
    scgi_temp_path %[3]s;
    include %[4]s/*.conf;
}
`, userLine, dir, tmp, vhostsDir)
	confFile := filepath.Join(dir, "nginx.conf")
	if err := os.WriteFile(confFile, []byte(conf), 0644); err != nil {
		t.Fatal(err)
	}

	// -e keeps nginx from opening the system error log before it reads the
	// configuration, which a regular user cannot write.
	test := exec.Command(bin, "-t", "-p", dir, "-e", filepath.Join(dir, "nginx-error.log"), "-c", confFile)
	if out, err := test.CombinedOutput(); err != nil {
		t.Fatalf("nginx rejected the WordPress vhost: %v\n%s", err, out)
	}
	startProcess(t, bin, []string{"-p", dir, "-e", filepath.Join(dir, "nginx-error.log"), "-c", confFile}, filepath.Join(dir, "nginx-error.log"))
}

// startProcess starts a foreground server and stops it when the test ends.
func startProcess(t *testing.T, bin string, args []string, logFile string) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", bin, err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		if t.Failed() {
			log, _ := os.ReadFile(logFile)
			t.Logf("%s output:\n%s\n%s", filepath.Base(bin), out.String(), log)
		}
	})
}

func waitForPort(t *testing.T, port int) {
	t.Helper()
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if conn, err := net.Dial("tcp", addr); err == nil {
			conn.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("nginx did not start listening on %s", addr)
}

// testClient sends every request for host to the local nginx, on the HTTPS or
// HTTP port by scheme, and does not follow redirects.
func testClient(httpsPort, httpPort int, host string) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{ServerName: host, InsecureSkipVerify: true}, //nolint:gosec // self-signed test certificate
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				port := httpPort
				if strings.HasSuffix(addr, ":443") {
					port = httpsPort
				}
				return dialer.DialContext(ctx, network, fmt.Sprintf("127.0.0.1:%d", port))
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
