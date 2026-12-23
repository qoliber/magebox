package php

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// A PHP-FPM master MageBox starts itself (shared per PHP version, or one per
// isolated project) is known by its configuration file: php-fpm names itself
// "php-fpm: master process (<config>)". The PID file alone cannot be trusted.
// It survives reboots, and its PID may then belong to an unrelated process:
// MageBox would skip the start, signal that process and report success while
// every site returns 502.
type fpmMaster struct {
	pidPath    string
	configPath string
}

// Timeouts for the master's lifecycle
var (
	fpmStopTimeout   = 10 * time.Second // SIGTERM to exit, before SIGKILL
	fpmSocketTimeout = 10 * time.Second // start or reload to a listening socket
)

// running returns the PID of the master when it runs. It checks that the PID
// in the PID file is this master, and otherwise looks for the master among
// the running processes, so a master whose PID file was lost is found too.
// The PID file is corrected or removed to match.
func (m fpmMaster) running() (int, bool) {
	if pid, err := readPIDFile(m.pidPath); err == nil {
		if cmd, ok := processCommand(pid); ok && isMasterCommand(cmd, m.configPath) {
			return pid, true
		}
	}
	if pid := findMasterPID(m.configPath); pid > 0 {
		_ = os.WriteFile(m.pidPath, []byte(strconv.Itoa(pid)+"\n"), 0644)
		return pid, true
	}
	_ = os.Remove(m.pidPath)
	return 0, false
}

// stop ends the master and waits until it has exited, so that a master
// started next does not lose its sockets and PID file, which php-fpm removes
// on exit, to the old one.
func (m fpmMaster) stop() {
	pid, ok := m.running()
	if !ok {
		return
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	_ = proc.Signal(syscall.SIGTERM)
	if !waitForExit(pid, fpmStopTimeout) {
		_ = proc.Signal(syscall.SIGKILL)
		waitForExit(pid, 2*time.Second)
	}
	_ = os.Remove(m.pidPath)
}

// reload makes the master re-read its configuration (SIGUSR2).
func (m fpmMaster) reload() error {
	pid, ok := m.running()
	if !ok {
		return fmt.Errorf("php-fpm master for %s is not running", m.configPath)
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return proc.Signal(syscall.SIGUSR2)
}

// readPIDFile reads a PID file.
func readPIDFile(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("invalid PID file %s", path)
	}
	return pid, nil
}

// isMasterCommand reports whether a process command line is the php-fpm
// master for configPath. When the command line shows a php-fpm master for
// another configuration, or a worker, it is not this one. When it shows php-fpm without
// the title, as some systems report it, it is taken to be this one.
func isMasterCommand(cmd, configPath string) bool {
	if strings.Contains(cmd, "master process ("+configPath+")") {
		return true
	}
	if strings.Contains(cmd, "master process (") || strings.Contains(cmd, "php-fpm: pool ") {
		return false
	}
	return strings.Contains(filepath.Base(strings.Fields(cmd + " x")[0]), "php-fpm")
}

// processCommand returns the command line of a running process.
func processCommand(pid int) (string, bool) {
	if runtime.GOOS == "linux" {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if err != nil {
			return "", false
		}
		cmd := strings.TrimSpace(strings.ReplaceAll(string(data), "\x00", " "))
		return cmd, cmd != ""
	}
	out, err := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return "", false
	}
	cmd := strings.TrimSpace(string(out))
	return cmd, cmd != ""
}

// findMasterPID returns the PID of the php-fpm master for configPath, or 0.
func findMasterPID(configPath string) int {
	want := "master process (" + configPath + ")"
	if runtime.GOOS == "linux" {
		entries, err := os.ReadDir("/proc")
		if err != nil {
			return 0
		}
		for _, e := range entries {
			pid, err := strconv.Atoi(e.Name())
			if err != nil {
				continue
			}
			if cmd, ok := processCommand(pid); ok && strings.Contains(cmd, want) {
				return pid
			}
		}
		return 0
	}
	out, err := exec.Command("ps", "-axo", "pid=,command=").Output()
	if err != nil {
		return 0
	}
	scanner := bufio.NewScanner(strings.NewReader(string(out)))
	for scanner.Scan() {
		pidField, cmd, _ := strings.Cut(strings.TrimSpace(scanner.Text()), " ")
		if strings.Contains(cmd, want) {
			if pid, err := strconv.Atoi(pidField); err == nil {
				return pid
			}
		}
	}
	return 0
}

// processAlive reports whether a process exists.
func processAlive(pid int) bool {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = proc.Signal(syscall.Signal(0))
	return err == nil || err == syscall.EPERM
}

// waitForExit waits until a process has exited, or the timeout passed.
func waitForExit(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if !processAlive(pid) {
			return true
		}
		// A child of this process (a master started in this run, before it
		// daemonized) stays a zombie until reaped; it no longer listens.
		if cmd, ok := processCommand(pid); !ok || cmd == "" {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// socketAccepts reports whether something accepts connections on a Unix
// socket: whether PHP-FPM actually serves it, not whether the file exists.
func socketAccepts(path string) bool {
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// waitForSocket waits until a Unix socket accepts connections.
func waitForSocket(path string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if socketAccepts(path) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// poolSocketPaths returns the Unix socket paths the pool files in dir listen
// on.
func poolSocketPaths(dir string) []string {
	files, _ := filepath.Glob(filepath.Join(dir, "*.conf"))
	var paths []string
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
			if !ok || strings.TrimSpace(key) != "listen" {
				continue
			}
			if value = strings.TrimSpace(value); strings.HasPrefix(value, "/") {
				paths = append(paths, value)
			}
		}
	}
	return paths
}

// clearSockets removes socket files before a master that will listen on them
// starts. php-fpm refuses to start at all, for every pool, when one of its
// socket paths accepts connections ("Another FPM instance seems to already
// listen"): an old master whose sockets survived, or another process that
// took the path. Removing the file frees the path; a process still holding
// it keeps running unreachable. It returns the paths that were in use.
func clearSockets(paths []string) []string {
	var inUse []string
	for _, p := range paths {
		if _, err := os.Lstat(p); err != nil {
			continue
		}
		if socketAccepts(p) {
			inUse = append(inUse, p)
		}
		_ = os.Remove(p)
	}
	return inUse
}

// tailLines returns the last n non-empty lines of a file, for error messages.
func tailLines(path string, n int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var lines []string
	for _, l := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, strings.TrimSpace(l))
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
