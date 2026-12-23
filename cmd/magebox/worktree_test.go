package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"qoliber/magebox/internal/config"
	"qoliber/magebox/internal/database"
	"qoliber/magebox/internal/worktree"
)

func TestSQLString(t *testing.T) {
	if got := sqlString(`it's \ ok`); got != `'it\'s \\ ok'` {
		t.Errorf("sqlString = %s", got)
	}
}

func run(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	c := exec.Command(name, args...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0755); err != nil {
			t.Fatal(err)
		}
	}
}

// A project that ignores Magento's base files must get them in the worktree,
// and removing the worktree must leave the main project's media alone.
func TestWorktreeFiles(t *testing.T) {
	for _, link := range []bool{false, true} {
		name := "copy media"
		if link {
			name = "link media"
		}
		t.Run(name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			run(t, root, "git", "init", "-q")
			write(t, root, map[string]string{
				".gitignore":          "/vendor/\n/bin/magento\n/pub/index.php\n/pub/media/catalog/\n/app/etc/env.php\n/var/\n",
				".magebox.yaml":       "name: shop\n",
				"pub/media/.htaccess": "tracked",
			})
			run(t, root, "git", "add", "-A")
			run(t, root, "git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "init")
			write(t, root, map[string]string{
				"vendor/autoload.php":     "main",
				"bin/magento":             "main",
				"pub/index.php":           "main",
				"pub/media/catalog/a.jpg": "main",
				"app/etc/env.php":         "main",
				"var/log/system.log":      "main",
			})

			s := &worktreeSetup{
				Name: "qa", MainRoot: root, Path: worktree.Dir(root, "qa"),
				MainCfg: &config.Config{Name: "shop"}, LinkMedia: link,
			}
			if err := s.ensureGitWorktree(""); err != nil {
				t.Fatal(err)
			}
			s.ensureGitExclude()
			state := &worktree.State{}
			s.ensureDependencies(state)

			for _, rel := range []string{"vendor/autoload.php", "bin/magento", "pub/index.php", "pub/media/catalog/a.jpg"} {
				info, err := os.Stat(filepath.Join(s.Path, rel))
				if err != nil {
					t.Errorf("%s is missing in the worktree", rel)
				} else if info.Mode().Perm()&0100 == 0 {
					t.Errorf("%s lost its executable bit", rel)
				}
			}
			for _, rel := range []string{"app/etc/env.php", "var"} {
				if fileExists(filepath.Join(s.Path, rel)) {
					t.Errorf("%s was copied", rel)
				}
			}
			if info, err := os.Lstat(filepath.Join(s.Path, "pub/media/catalog")); err != nil || (info.Mode()&os.ModeSymlink != 0) != link {
				t.Errorf("pub/media/catalog: %v, %v, want link = %v", info, err, link)
			}

			// The worktree's own changes survive the next run.
			write(t, s.Path, map[string]string{"bin/magento": "worktree"})
			s.ensureDependencies(state)
			if got, _ := os.ReadFile(filepath.Join(s.Path, "bin/magento")); string(got) != "worktree" {
				t.Errorf("bin/magento was overwritten: %q", got)
			}

			if status := run(t, s.Path, "git", "status", "--porcelain"); status != "" {
				t.Errorf("worktree is not clean:\n%s", status)
			}
			run(t, root, "git", "worktree", "remove", s.Path)
			if got, _ := os.ReadFile(filepath.Join(root, "pub/media/catalog/a.jpg")); string(got) != "main" {
				t.Errorf("the main project's media changed: %q", got)
			}
		})
	}
}

// TestCopyDatabase copies a database on real servers, in containers of its own.
// It runs only when MAGEBOX_TEST_DOCKER is set.
func TestCopyDatabase(t *testing.T) {
	if os.Getenv("MAGEBOX_TEST_DOCKER") == "" {
		t.Skip("set MAGEBOX_TEST_DOCKER=1 to run")
	}
	for _, tt := range []struct{ engine, image, version string }{
		// The versions only name the test containers, so they never match one
		// of MageBox's own.
		{"mysql", "mysql:8.0", "8.0.999"},
		{"mariadb", "mariadb:11.4", "11.4.999"},
	} {
		t.Run(tt.engine, func(t *testing.T) {
			t.Parallel()
			db, err := database.New(tt.engine, tt.version)
			if err != nil {
				t.Fatal(err)
			}
			run(t, "", "docker", "run", "-d", "--rm", "--name", db.ContainerName(), "-e", "MYSQL_ROOT_PASSWORD="+database.Password, tt.image)
			t.Cleanup(func() { _ = exec.Command("docker", "rm", "-fv", db.ContainerName()).Run() })
			if err := db.WaitReady(90 * time.Second); err != nil {
				t.Fatal(err)
			}
			query := func(name, sql string) string {
				t.Helper()
				out, err := db.Query(name, sql)
				if err != nil {
					t.Fatalf("%s: %v", sql, err)
				}
				return strings.TrimSpace(out)
			}
			if _, err := db.CreateDatabase("shop"); err != nil {
				t.Fatal(err)
			}
			query("shop", "CREATE TABLE product (id INT PRIMARY KEY); INSERT INTO product VALUES (1),(2);"+
				"CREATE TABLE quote (id INT PRIMARY KEY); INSERT INTO quote VALUES (1);"+
				"CREATE TRIGGER t AFTER INSERT ON product FOR EACH ROW DELETE FROM quote WHERE id = NEW.id")

			if err := copyDatabase(&db, "shop", "shop_qa", "@quotes"); err != nil {
				t.Fatal(err)
			}
			for sql, want := range map[string]string{
				"SELECT COUNT(*) FROM shop_qa.product":                                              "2",
				"SELECT COUNT(*) FROM shop_qa.quote":                                                "0",
				"SELECT COUNT(*) FROM shop.quote":                                                   "1",
				"SELECT COUNT(*) FROM information_schema.triggers WHERE trigger_schema = 'shop_qa'": "1",
			} {
				if got := query("", sql); got != want {
					t.Errorf("%s = %s, want %s", sql, got, want)
				}
			}
			if err := copyDatabase(&db, "missing", "shop_x", ""); err == nil {
				t.Error("copying a missing database succeeded")
			}
		})
	}
}
