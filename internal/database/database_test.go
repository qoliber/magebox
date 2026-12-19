package database

import (
	"strings"
	"testing"
)

func mustNew(t *testing.T, name, version string) Instance {
	t.Helper()
	inst, err := New(name, version)
	if err != nil {
		t.Fatalf("New(%q, %q): %v", name, version, err)
	}
	return inst
}

// Every port MageBox has handed out must stay where it is: tools and env files
// on users' machines point at them.
func TestHostPort_KeepsExistingPorts(t *testing.T) {
	tests := []struct {
		engine, version string
		port            int
	}{
		{"mysql", "5.7", 33057},
		{"mysql", "8.0", 33080},
		{"mysql", "8.4", 33084},
		{"mariadb", "10.4", 33104},
		{"mariadb", "10.5", 33105},
		{"mariadb", "10.6", 33106},
		{"mariadb", "10.11", 33111},
		{"mariadb", "11.0", 33110},
		{"mariadb", "11.4", 33114},
	}
	for _, tt := range tests {
		t.Run(tt.engine+" "+tt.version, func(t *testing.T) {
			if got := mustNew(t, tt.engine, tt.version).HostPort(); got != tt.port {
				t.Errorf("HostPort() = %d, want %d", got, tt.port)
			}
		})
	}
}

// Versions MageBox does not list used to fall back to 33080 or 33106 and
// collide with another container. They now get their own port.
func TestHostPort_UnlistedVersions(t *testing.T) {
	tests := []struct {
		engine, version string
		port            int
	}{
		{"mysql", "9.1", 33091},
		{"mysql", "8.0.36", 33080},
		{"mariadb", "11.8", 33118},
		{"mariadb", "12.3", 33123},
		{"postgres", "15", 54315},
		{"postgres", "18", 54318},
		{"postgres", "18.1", 54318},
		{"postgres", "19", 54319},
	}
	for _, tt := range tests {
		t.Run(tt.engine+" "+tt.version, func(t *testing.T) {
			if got := mustNew(t, tt.engine, tt.version).HostPort(); got != tt.port {
				t.Errorf("HostPort() = %d, want %d", got, tt.port)
			}
		})
	}
}

func TestHostPort_ListedVersionsAreUnique(t *testing.T) {
	seen := map[int]string{}
	for _, e := range Engines() {
		for _, v := range e.Versions() {
			port := e.HostPort(v)
			if other, dup := seen[port]; dup {
				t.Errorf("%s %s and %s share port %d", e.Name(), v, other, port)
			}
			seen[port] = e.Name() + " " + v
		}
	}
}

func TestNew(t *testing.T) {
	tests := []struct {
		name, engine, version string
		wantVersion           string
		wantErr               bool
	}{
		{"empty version is the default", "mysql", "", "8.0", false},
		{"mariadb default", "mariadb", "", "10.6", false},
		{"postgres default", "postgres", "", "18", false},
		{"listed version", "mariadb", "10.11", "10.11", false},
		{"unknown engine", "oracle", "19", "", true},
		{"mysql needs a minor", "mysql", "8", "", true},
		{"garbage version", "mysql", "latest", "", true},
		{"postgres takes no patch", "postgres", "18.1.2", "", true},
		{"negative-looking version", "postgres", "-1", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inst, err := New(tt.engine, tt.version)
			if (err != nil) != tt.wantErr {
				t.Fatalf("New() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && inst.Version != tt.wantVersion {
				t.Errorf("Version = %q, want %q", inst.Version, tt.wantVersion)
			}
		})
	}
}

func TestInstanceNames(t *testing.T) {
	tests := []struct {
		engine, version                   string
		service, container, volume, label string
	}{
		{"mysql", "8.0", "mysql80", "magebox-mysql-8.0", "mysql80_data", "MySQL 8.0"},
		{"mariadb", "10.11", "mariadb1011", "magebox-mariadb-10.11", "mariadb1011_data", "MariaDB 10.11"},
		{"postgres", "18", "postgres18", "magebox-postgres-18", "postgres18_data", "PostgreSQL 18"},
	}
	for _, tt := range tests {
		t.Run(tt.container, func(t *testing.T) {
			inst := mustNew(t, tt.engine, tt.version)
			if got := inst.ServiceName(); got != tt.service {
				t.Errorf("ServiceName() = %q, want %q", got, tt.service)
			}
			if got := inst.ContainerName(); got != tt.container {
				t.Errorf("ContainerName() = %q, want %q", got, tt.container)
			}
			if got := inst.VolumeName(); got != tt.volume {
				t.Errorf("VolumeName() = %q, want %q", got, tt.volume)
			}
			if got := inst.Label(); got != tt.label {
				t.Errorf("Label() = %q, want %q", got, tt.label)
			}
		})
	}
}

// MariaDB 11.0 removed the mysql, mysqldump and mysqladmin names.
func TestMySQLFamilyBinaries(t *testing.T) {
	tests := []struct {
		engine, version     string
		client, dump, admin string
	}{
		{"mysql", "8.0", "mysql", "mysqldump", "mysqladmin"},
		{"mariadb", "10.11", "mysql", "mysqldump", "mysqladmin"},
		{"mariadb", "11.0", "mariadb", "mariadb-dump", "mariadb-admin"},
		{"mariadb", "12.3", "mariadb", "mariadb-dump", "mariadb-admin"},
	}
	for _, tt := range tests {
		t.Run(tt.engine+" "+tt.version, func(t *testing.T) {
			e, _ := Get(tt.engine)
			if got := e.ShellArgs(tt.version, "db")[0]; got != tt.client {
				t.Errorf("client = %q, want %q", got, tt.client)
			}
			if got := e.DumpArgs(tt.version, "db", false)[0]; got != tt.dump {
				t.Errorf("dump = %q, want %q", got, tt.dump)
			}
			if got := e.TopArgs(tt.version)[0]; got != tt.admin {
				t.Errorf("admin = %q, want %q", got, tt.admin)
			}
		})
	}
}

func TestCommandArgs(t *testing.T) {
	mysql, _ := Get("mysql")
	pg, _ := Get("postgres")
	tests := []struct {
		name string
		got  []string
		want string
	}{
		{"mysql shell", mysql.ShellArgs("8.0", "shop"), "mysql -uroot -pmagebox shop"},
		{"mysql export", mysql.DumpArgs("8.0", "shop", false), "mysqldump -uroot -pmagebox --no-tablespaces shop"},
		{"mysql snapshot", mysql.DumpArgs("8.0", "shop", true), "mysqldump -uroot -pmagebox --no-tablespaces --single-transaction shop"},
		{"mysql query", mysql.QueryArgs("8.0", "", "SELECT 1"), "mysql -uroot -pmagebox -N -B -e SELECT 1"},
		{"mysql query on db", mysql.QueryArgs("8.0", "shop", "SELECT 1"), "mysql -uroot -pmagebox -N -B shop -e SELECT 1"},
		{"postgres shell", pg.ShellArgs("18", "app"), "psql -U root -d app"},
		{"postgres import", pg.ImportArgs("18", "app"), "psql -U root -d app -q -v ON_ERROR_STOP=1"},
		{"postgres dump", pg.DumpArgs("18", "app", true), "pg_dump -U root --no-owner --no-privileges app"},
		{"postgres query defaults to postgres db", pg.QueryArgs("18", "", "SELECT 1"), "psql -U root -d postgres -t -A -F \t -v ON_ERROR_STOP=1 -c SELECT 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := strings.Join(tt.got, " "); got != tt.want {
				t.Errorf("args = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSQLQuoting(t *testing.T) {
	mysql, _ := Get("mysql")
	pg, _ := Get("postgres")
	tests := []struct {
		name, got, want string
	}{
		{"mysql create", mysql.CreateDatabaseSQL("my_shop"), "CREATE DATABASE IF NOT EXISTS `my_shop` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"},
		{"mysql backtick escaped", mysql.DropDatabaseSQL("a`b"), "DROP DATABASE IF EXISTS `a``b`"},
		{"mysql literal escaped", mysql.DatabaseExistsSQL(`o'r\`), `SELECT SCHEMA_NAME FROM INFORMATION_SCHEMA.SCHEMATA WHERE SCHEMA_NAME = 'o''r\\'`},
		{"postgres create", pg.CreateDatabaseSQL("app"), `CREATE DATABASE "app" ENCODING 'UTF8'`},
		{"postgres drop forces", pg.DropDatabaseSQL(`a"b`), `DROP DATABASE IF EXISTS "a""b" WITH (FORCE)`},
		{"postgres literal escaped", pg.DatabaseExistsSQL("o'r"), `SELECT datname FROM pg_database WHERE datname = 'o''r'`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("got  %s\nwant %s", tt.got, tt.want)
			}
		})
	}
}

func TestContainer(t *testing.T) {
	t.Run("mysql", func(t *testing.T) {
		c := mustNew(t, "mysql", "8.0").Engine.Container("8.0", "1g")
		if c.Image != "mysql:8.0" || c.DataPath != "/var/lib/mysql" {
			t.Errorf("image %q, data %q", c.Image, c.DataPath)
		}
		if c.Env["MYSQL_ROOT_PASSWORD"] != Password || c.Env["MYSQL_INNODB_BUFFER_POOL_SIZE"] != "1g" {
			t.Errorf("env = %v", c.Env)
		}
		if c.CustomConfig == nil || c.CustomConfig.File != "mysql-custom.cnf" {
			t.Errorf("custom config = %+v", c.CustomConfig)
		}
	})
	t.Run("mariadb", func(t *testing.T) {
		c := mustNew(t, "mariadb", "11.4").Engine.Container("11.4", "")
		if c.Image != "mariadb:11.4" || c.HealthCheck[1] != "healthcheck.sh" {
			t.Errorf("image %q, health %v", c.Image, c.HealthCheck)
		}
		if _, set := c.Env["MARIADB_INNODB_BUFFER_POOL_SIZE"]; set {
			t.Error("no memory given, no buffer pool size expected")
		}
	})
	t.Run("postgres 18 data path and memory", func(t *testing.T) {
		c := mustNew(t, "postgres", "18").Engine.Container("18", "1g")
		if c.Image != "postgres:18" || c.DataPath != "/var/lib/postgresql" {
			t.Errorf("image %q, data %q", c.Image, c.DataPath)
		}
		if c.Env["POSTGRES_USER"] != User || c.Env["POSTGRES_PASSWORD"] != Password {
			t.Errorf("env = %v", c.Env)
		}
		if c.Command != "postgres -c shared_buffers=1GB" {
			t.Errorf("command = %q", c.Command)
		}
		if c.CustomConfig != nil {
			t.Error("postgres takes no custom config file")
		}
	})
	t.Run("postgres before 18 data path", func(t *testing.T) {
		c := mustNew(t, "postgres", "17").Engine.Container("17", "")
		if c.DataPath != "/var/lib/postgresql/data" || c.Command != "" {
			t.Errorf("data %q, command %q", c.DataPath, c.Command)
		}
	})
}

func TestPostgresMemory(t *testing.T) {
	for in, want := range map[string]string{"1g": "1GB", "512m": "512MB", "2048k": "2048kB", "1G": "1GB", "256MB": "256MB"} {
		if got := postgresMemory(in); got != want {
			t.Errorf("postgresMemory(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExecFlags(t *testing.T) {
	inst := mustNew(t, "postgres", "18")
	tests := []struct {
		interactive, tty bool
		want             string
	}{
		{false, false, "docker exec magebox-postgres-18 psql"},
		{true, false, "docker exec -i magebox-postgres-18 psql"},
		{true, true, "docker exec -it magebox-postgres-18 psql"},
	}
	for _, tt := range tests {
		if got := strings.Join(inst.Exec(tt.interactive, tt.tty, "psql").Args, " "); got != tt.want {
			t.Errorf("Exec(%v, %v) = %q, want %q", tt.interactive, tt.tty, got, tt.want)
		}
	}
}

func TestFamilies(t *testing.T) {
	for name, want := range map[string]Family{"mysql": MySQLFamily, "mariadb": MySQLFamily, "postgres": PostgresFamily} {
		e, ok := Get(name)
		if !ok || e.Family() != want {
			t.Errorf("%s family = %v, want %v", name, e.Family(), want)
		}
	}
	if got := strings.Join(Names(), ","); got != "mysql,mariadb,postgres" {
		t.Errorf("Names() = %s", got)
	}
}

func TestErrorSummary(t *testing.T) {
	tests := []struct {
		name, stderr, want string
	}{
		{"psql caret is skipped",
			"psql:<stdin>:2: ERROR:  syntax error at or near \"THIS\"\nLINE 1: THIS IS NOT SQL;\n        ^\n",
			`psql:<stdin>:2: ERROR:  syntax error at or near "THIS"`},
		{"mysql password warning is skipped",
			"mysql: [Warning] Using a password on the command line interface can be insecure.\nERROR 1064 (42000) at line 2: You have an error in your SQL syntax\n",
			"ERROR 1064 (42000) at line 2: You have an error in your SQL syntax"},
		{"no ERROR line falls back to the last line", "something\nfailed to connect\n\n", "failed to connect"},
		{"empty", "  \n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ErrorSummary(tt.stderr); got != tt.want {
				t.Errorf("ErrorSummary() = %q, want %q", got, tt.want)
			}
		})
	}
}
