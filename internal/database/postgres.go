package database

import (
	"fmt"
	"strings"
)

// postgres implements PostgreSQL, from the official postgres image.
type postgres struct{}

func newPostgres() Engine { return postgres{} }

func (postgres) Name() string        { return "postgres" }
func (postgres) DisplayName() string { return "PostgreSQL" }
func (postgres) Family() Family      { return PostgresFamily }

// Versions are the majors that still receive updates. 13 and 14 are past end
// of life.
func (postgres) Versions() []string     { return []string{"19", "18", "17", "16", "15"} }
func (postgres) DefaultVersion() string { return "18" }
func (postgres) ContainerPort() int     { return 5432 }
func (postgres) StandardPort() int      { return 5432 }

// ValidVersion accepts a major, optionally with a minor ("18", "18.1").
func (postgres) ValidVersion(version string) bool {
	parts, ok := versionParts(version)
	return ok && len(parts) <= 2
}

// HostPort is 54300 + major: PostgreSQL 18 is 54318.
func (p postgres) HostPort(version string) int {
	parts, ok := versionParts(version)
	if !ok {
		parts, _ = versionParts(p.DefaultVersion())
	}
	return 54300 + parts[0]
}

// dataPath is where the image keeps its data. From 18 on the image declares
// its volume at /var/lib/postgresql and keeps PGDATA in a versioned directory
// below it, so a later pg_upgrade can find both versions.
func (p postgres) dataPath(version string) string {
	if parts, ok := versionParts(version); ok && parts[0] >= 18 {
		return "/var/lib/postgresql"
	}
	return "/var/lib/postgresql/data"
}

func (p postgres) Container(version, memory string) Container {
	c := Container{
		Image: "postgres:" + version,
		Env: map[string]string{
			"POSTGRES_USER":     User,
			"POSTGRES_PASSWORD": Password,
		},
		DataPath: p.dataPath(version),
		// The first start runs initdb against a server that only listens on
		// the socket, so checking over TCP waits for the real server.
		HealthCheck: []string{"CMD", "pg_isready", "-U", User, "-h", "127.0.0.1"},
	}
	if memory != "" {
		c.Command = "postgres -c shared_buffers=" + postgresMemory(memory)
	}
	return c
}

// Commands connect over the container's local socket, which the image trusts,
// so no password is passed.

func (postgres) ShellArgs(version, db string) []string {
	return []string{"psql", "-U", User, "-d", db}
}

// ImportArgs stops at the first error, as the mysql client does.
func (postgres) ImportArgs(version, db string) []string {
	return []string{"psql", "-U", User, "-d", db, "-q", "-v", "ON_ERROR_STOP=1"}
}

// DumpArgs leaves out ownership and grants, which name roles that may not
// exist where the dump is restored. pg_dump is always consistent.
func (postgres) DumpArgs(version, db string, snapshot bool) []string {
	return []string{"pg_dump", "-U", User, "--no-owner", "--no-privileges", db}
}

func (postgres) QueryArgs(version, db, sql string) []string {
	if db == "" {
		db = "postgres"
	}
	return []string{"psql", "-U", User, "-d", db, "-t", "-A", "-F", "\t", "-v", "ON_ERROR_STOP=1", "-c", sql}
}

// TopArgs shows the server's client sessions, refreshed every two seconds.
func (postgres) TopArgs(version string) []string {
	query := "SELECT pid, usename AS user, datname AS database, client_addr, state, " +
		"now() - query_start AS duration, left(query, 80) AS query " +
		"FROM pg_stat_activity WHERE pid <> pg_backend_pid() AND backend_type = 'client backend' " +
		"ORDER BY query_start NULLS LAST"
	// psql takes \watch only from a script, not from a second -c, so the query
	// and \watch are piped in. The query is an argument, not part of the script.
	script := `printf '%s\n\\watch 2\n' "$1" | psql -U ` + User + ` -d postgres`
	return []string{"sh", "-c", script, "sh", query}
}

func (postgres) ReadyArgs(version string) []string {
	return []string{"pg_isready", "-U", User, "-h", "127.0.0.1"}
}

func (postgres) quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// CreateDatabaseSQL has no IF NOT EXISTS in PostgreSQL. Instance.CreateDatabase
// checks first.
func (p postgres) CreateDatabaseSQL(db string) string {
	return fmt.Sprintf("CREATE DATABASE %s ENCODING 'UTF8'", p.quoteIdent(db))
}

// DropDatabaseSQL ends other sessions on the database first, as dropping a
// MySQL database does not wait for them either.
func (p postgres) DropDatabaseSQL(db string) string {
	return "DROP DATABASE IF EXISTS " + p.quoteIdent(db) + " WITH (FORCE)"
}

func (postgres) DatabaseExistsSQL(db string) string {
	return "SELECT datname FROM pg_database WHERE datname = " + quoteLiteral(db, false)
}
