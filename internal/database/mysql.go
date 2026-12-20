package database

import (
	"fmt"
	"strings"
)

// mysqlFamily implements MySQL and MariaDB, which share their protocol,
// clients and SQL dialect and differ in images, health checks and, from
// MariaDB 11.0 on, binary names.
type mysqlFamily struct {
	name           string
	displayName    string
	versions       []string
	defaultVersion string
	memoryEnv      string // environment variable for the InnoDB buffer pool size
	configFile     string // custom config file name in ~/.magebox/docker
	mariadb        bool
}

func newMySQL() Engine {
	return &mysqlFamily{
		name:           "mysql",
		displayName:    "MySQL",
		versions:       []string{"8.4", "8.0", "5.7"},
		defaultVersion: "8.0",
		memoryEnv:      "MYSQL_INNODB_BUFFER_POOL_SIZE",
		configFile:     "mysql-custom.cnf",
	}
}

func newMariaDB() Engine {
	return &mysqlFamily{
		name:           "mariadb",
		displayName:    "MariaDB",
		versions:       []string{"11.4", "11.0", "10.11", "10.6", "10.5", "10.4"},
		defaultVersion: "10.6",
		memoryEnv:      "MARIADB_INNODB_BUFFER_POOL_SIZE",
		configFile:     "mariadb-custom.cnf",
		mariadb:        true,
	}
}

func (e *mysqlFamily) Name() string           { return e.name }
func (e *mysqlFamily) DisplayName() string    { return e.displayName }
func (e *mysqlFamily) Family() Family         { return MySQLFamily }
func (e *mysqlFamily) Versions() []string     { return append([]string(nil), e.versions...) }
func (e *mysqlFamily) DefaultVersion() string { return e.defaultVersion }
func (e *mysqlFamily) ContainerPort() int     { return 3306 }
func (e *mysqlFamily) StandardPort() int      { return 3306 }

// ValidVersion accepts major.minor, optionally with a patch level.
func (e *mysqlFamily) ValidVersion(version string) bool {
	parts, ok := versionParts(version)
	return ok && len(parts) >= 2
}

// HostPort is 33000 + major*10 + minor: MySQL 8.0 is 33080, MariaDB 10.11 is
// 33111, MariaDB 11.4 is 33114. Every port MageBox has used follows it, so a
// version it does not list still gets its own port.
func (e *mysqlFamily) HostPort(version string) int {
	parts, ok := versionParts(version)
	if !ok || len(parts) < 2 {
		parts, _ = versionParts(e.defaultVersion)
	}
	return 33000 + parts[0]*10 + parts[1]
}

// modernBinaries reports whether this is MariaDB 11.0 or newer, whose images
// no longer ship the mysql, mysqldump and mysqladmin names.
func (e *mysqlFamily) modernBinaries(version string) bool {
	if !e.mariadb {
		return false
	}
	parts, ok := versionParts(version)
	return ok && parts[0] >= 11
}

func (e *mysqlFamily) clientBin(version string) string {
	if e.modernBinaries(version) {
		return "mariadb"
	}
	return "mysql"
}

func (e *mysqlFamily) dumpBin(version string) string {
	if e.modernBinaries(version) {
		return "mariadb-dump"
	}
	return "mysqldump"
}

func (e *mysqlFamily) adminBin(version string) string {
	if e.modernBinaries(version) {
		return "mariadb-admin"
	}
	return "mysqladmin"
}

func (e *mysqlFamily) auth() []string {
	return []string{"-u" + User, "-p" + Password}
}

func (e *mysqlFamily) Container(version, memory string) Container {
	env := map[string]string{"MYSQL_ROOT_PASSWORD": Password}
	if memory != "" {
		env[e.memoryEnv] = memory
	}
	health := []string{"CMD", "mysqladmin", "ping", "-h", "localhost", "-u" + User, "-p" + Password}
	if e.mariadb {
		health = []string{"CMD", "healthcheck.sh", "--connect", "--innodb_initialized"}
	}
	return Container{
		Image:        fmt.Sprintf("%s:%s", e.name, version),
		Env:          env,
		DataPath:     "/var/lib/mysql",
		HealthCheck:  health,
		CustomConfig: &CustomConfig{File: e.configFile, Target: "/etc/mysql/conf.d/custom.cnf"},
	}
}

func (e *mysqlFamily) ShellArgs(version, db string) []string {
	return append(append([]string{e.clientBin(version)}, e.auth()...), db)
}

func (e *mysqlFamily) ImportArgs(version, db string) []string {
	return e.ShellArgs(version, db)
}

// DumpArgs skips TABLESPACE statements, which need privileges on import. A
// snapshot also runs in one transaction, so it is consistent.
func (e *mysqlFamily) DumpArgs(version, db string, snapshot bool) []string {
	args := append([]string{e.dumpBin(version)}, e.auth()...)
	args = append(args, "--no-tablespaces")
	if snapshot {
		args = append(args, "--single-transaction")
	}
	return append(args, db)
}

func (e *mysqlFamily) QueryArgs(version, db, sql string) []string {
	args := append([]string{e.clientBin(version)}, e.auth()...)
	args = append(args, "-N", "-B")
	if db != "" {
		args = append(args, db)
	}
	return append(args, "-e", sql)
}

func (e *mysqlFamily) TopArgs(version string) []string {
	args := append([]string{e.adminBin(version)}, e.auth()...)
	return append(args, "processlist", "--sleep=2", "--verbose")
}

func (e *mysqlFamily) ReadyArgs(version string) []string {
	args := append([]string{e.clientBin(version)}, e.auth()...)
	return append(args, "-h", "127.0.0.1", "-e", "SELECT 1")
}

func (e *mysqlFamily) quoteIdent(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

func (e *mysqlFamily) CreateDatabaseSQL(db string) string {
	return fmt.Sprintf("CREATE DATABASE IF NOT EXISTS %s CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci", e.quoteIdent(db))
}

func (e *mysqlFamily) DropDatabaseSQL(db string) string {
	return "DROP DATABASE IF EXISTS " + e.quoteIdent(db)
}

func (e *mysqlFamily) DatabaseExistsSQL(db string) string {
	return "SELECT SCHEMA_NAME FROM INFORMATION_SCHEMA.SCHEMATA WHERE SCHEMA_NAME = " + quoteLiteral(db, true)
}
