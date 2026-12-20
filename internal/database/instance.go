package database

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Instance is one engine at one version: the database server a project uses.
// Every project on the same instance shares its container.
type Instance struct {
	Engine  Engine
	Version string
}

// New returns the instance for engine name at version. An empty version means
// the engine's default version.
func New(name, version string) (Instance, error) {
	e, ok := Get(name)
	if !ok {
		return Instance{}, fmt.Errorf("unknown database engine %q, expected one of: %s", name, strings.Join(Names(), ", "))
	}
	if version == "" {
		version = e.DefaultVersion()
	}
	if !e.ValidVersion(version) {
		return Instance{}, invalidVersionError(e, version)
	}
	return Instance{Engine: e, Version: version}, nil
}

// ServiceName is the compose service name: "mysql80", "mariadb1011", "postgres18".
func (i Instance) ServiceName() string {
	return i.Engine.Name() + strings.ReplaceAll(i.Version, ".", "")
}

// ContainerName is the Docker container name: "magebox-mysql-8.0".
func (i Instance) ContainerName() string {
	return "magebox-" + i.Engine.Name() + "-" + i.Version
}

// VolumeName is the compose volume holding the data: "mysql80_data".
func (i Instance) VolumeName() string {
	return i.ServiceName() + "_data"
}

// HostPort is the port the instance listens on at 127.0.0.1.
func (i Instance) HostPort() int {
	return i.Engine.HostPort(i.Version)
}

// Label is the human-readable name: "MySQL 8.0", "PostgreSQL 18".
func (i Instance) Label() string {
	return i.Engine.DisplayName() + " " + i.Version
}

// Exec returns a docker exec command that runs args in the instance's
// container. interactive keeps stdin open, tty allocates a terminal.
func (i Instance) Exec(interactive, tty bool, args ...string) *exec.Cmd {
	dockerArgs := []string{"exec"}
	switch {
	case interactive && tty:
		dockerArgs = append(dockerArgs, "-it")
	case interactive:
		dockerArgs = append(dockerArgs, "-i")
	}
	dockerArgs = append(dockerArgs, i.ContainerName())
	return exec.Command("docker", append(dockerArgs, args...)...)
}

// ShellCmd opens an interactive client on db.
func (i Instance) ShellCmd(db string) *exec.Cmd {
	return i.Exec(true, true, i.Engine.ShellArgs(i.Version, db)...)
}

// ImportCmd reads SQL for db on its stdin.
func (i Instance) ImportCmd(db string) *exec.Cmd {
	return i.Exec(true, false, i.Engine.ImportArgs(i.Version, db)...)
}

// DumpCmd writes db as SQL to its stdout.
func (i Instance) DumpCmd(db string, snapshot bool) *exec.Cmd {
	return i.Exec(false, false, i.Engine.DumpArgs(i.Version, db, snapshot)...)
}

// TopCmd shows the server's sessions until interrupted.
func (i Instance) TopCmd() *exec.Cmd {
	return i.Exec(true, true, i.Engine.TopArgs(i.Version)...)
}

// Query runs sql, on db when it is not empty, and returns its rows.
func (i Instance) Query(db, sql string) (string, error) {
	cmd := i.Exec(false, false, i.Engine.QueryArgs(i.Version, db, sql)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := ErrorSummary(stderr.String()); msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	return string(out), nil
}

// DatabaseExists reports whether db exists on the instance.
func (i Instance) DatabaseExists(db string) (bool, error) {
	out, err := i.Query("", i.Engine.DatabaseExistsSQL(db))
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == db {
			return true, nil
		}
	}
	return false, nil
}

// CreateDatabase creates db unless it exists, and reports whether it did.
func (i Instance) CreateDatabase(db string) (bool, error) {
	exists, err := i.DatabaseExists(db)
	if err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	if _, err := i.Query("", i.Engine.CreateDatabaseSQL(db)); err != nil {
		return false, err
	}
	return true, nil
}

// DropDatabase drops db if it exists.
func (i Instance) DropDatabase(db string) error {
	_, err := i.Query("", i.Engine.DropDatabaseSQL(db))
	return err
}

// ResetDatabase drops db and creates it empty.
func (i Instance) ResetDatabase(db string) error {
	if err := i.DropDatabase(db); err != nil {
		return err
	}
	_, err := i.Query("", i.Engine.CreateDatabaseSQL(db))
	return err
}

// WaitReady waits until the server accepts connections, for at most timeout.
// A container's first start initializes its data directory before the real
// server listens, which takes from seconds to a minute.
func (i Instance) WaitReady(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if err := i.Exec(false, false, i.Engine.ReadyArgs(i.Version)...).Run(); err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not accept connections within %s", i.Label(), timeout)
		}
		time.Sleep(time.Second)
	}
}

// ErrorSummary picks the line of a client's stderr that says what went wrong:
// the last one with "ERROR" in it (psql "ERROR:", mysql "ERROR 1064"), else
// the last non-empty one. The rest is noise such as the warning about the
// password on the command line, or psql's caret under the error position.
func ErrorSummary(stderr string) string {
	var last string
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for j := len(lines) - 1; j >= 0; j-- {
		l := strings.TrimSpace(lines[j])
		if l == "" {
			continue
		}
		if strings.Contains(l, "ERROR") {
			return l
		}
		if last == "" {
			last = l
		}
	}
	return last
}
