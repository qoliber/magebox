// Package database is the one place that knows MageBox's database engines:
// their versions, host ports, images, containers and client commands. Other
// packages ask it instead of keeping their own copy.
package database

import (
	"fmt"
	"strconv"
	"strings"
)

// Credentials every MageBox database container is created with.
const (
	User     = "root"
	Password = "magebox"
)

// Family groups engines that the same tools work with. phpMyAdmin, magerun2,
// Magento's env.php and innotop only work with the MySQL family.
type Family int

const (
	MySQLFamily Family = iota
	PostgresFamily
)

// Container describes the Docker container for one engine version. The docker
// package turns it into a compose service.
type Container struct {
	Image       string
	Env         map[string]string
	DataPath    string // where the data volume is mounted in the container
	Command     string // optional compose command
	HealthCheck []string
	// CustomConfig is mounted read-only when its File exists in
	// ~/.magebox/docker. Nil when the engine takes no custom config file.
	CustomConfig *CustomConfig
}

// CustomConfig is a user-provided server config file and where it is mounted.
type CustomConfig struct {
	File   string // file name in ~/.magebox/docker
	Target string // mount path in the container
}

// Engine describes one database server product.
type Engine interface {
	Name() string        // services key and name prefix: "mysql", "mariadb", "postgres"
	DisplayName() string // "MySQL", "MariaDB", "PostgreSQL"
	Family() Family

	// Versions lists the versions MageBox offers and tests, newest first.
	// Other versions with a valid format work too.
	Versions() []string
	DefaultVersion() string
	ValidVersion(version string) bool
	HostPort(version string) int
	ContainerPort() int
	StandardPort() int

	Container(version, memory string) Container

	// Argument lists run inside the container. db may be empty for QueryArgs.
	ShellArgs(version, db string) []string
	ImportArgs(version, db string) []string // reads SQL on stdin
	DumpArgs(version, db string, snapshot bool) []string
	QueryArgs(version, db, sql string) []string // rows on stdout, tab separated, no header
	TopArgs(version string) []string            // runs until interrupted
	// ReadyArgs succeeds once the server accepts connections over TCP, which
	// the temporary server of a first start does not.
	ReadyArgs(version string) []string

	CreateDatabaseSQL(db string) string
	DropDatabaseSQL(db string) string
	DatabaseExistsSQL(db string) string // returns a row when the database exists
}

var engines = []Engine{
	newMySQL(),
	newMariaDB(),
	newPostgres(),
}

// Engines returns every engine in a fixed order: MySQL, MariaDB, PostgreSQL.
func Engines() []Engine {
	return append([]Engine(nil), engines...)
}

// Names returns the services keys of every engine, in Engines order.
func Names() []string {
	names := make([]string, len(engines))
	for i, e := range engines {
		names[i] = e.Name()
	}
	return names
}

// Get returns the engine registered under name.
func Get(name string) (Engine, bool) {
	for _, e := range engines {
		if e.Name() == name {
			return e, true
		}
	}
	return nil, false
}

// versionParts parses "8.0", "10.11" or "18" into numbers. It accepts at most
// three parts and requires every part to be a number.
func versionParts(version string) ([]int, bool) {
	if version == "" {
		return nil, false
	}
	fields := strings.Split(version, ".")
	if len(fields) > 3 {
		return nil, false
	}
	parts := make([]int, len(fields))
	for i, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 || f == "" {
			return nil, false
		}
		parts[i] = n
	}
	return parts, true
}

// quoteLiteral quotes s as an SQL string literal.
func quoteLiteral(s string, backslashEscapes bool) string {
	if backslashEscapes {
		s = strings.ReplaceAll(s, `\`, `\\`)
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// postgresMemory converts a MageBox memory value ("1g", "512m", "2048k") to a
// PostgreSQL size ("1GB", "512MB", "2048kB"). Other values are passed through.
func postgresMemory(memory string) string {
	m := strings.TrimSpace(strings.ToLower(memory))
	units := map[string]string{"g": "GB", "m": "MB", "k": "kB"}
	for suffix, unit := range units {
		if strings.HasSuffix(m, suffix) {
			n := strings.TrimSuffix(m, suffix)
			if _, err := strconv.Atoi(n); err == nil {
				return n + unit
			}
		}
	}
	return memory
}

// Error for a version that does not have a valid format for its engine.
func invalidVersionError(e Engine, version string) error {
	return fmt.Errorf("%s version %q is not valid, expected a version such as %s",
		e.DisplayName(), version, strings.Join(e.Versions(), ", "))
}
