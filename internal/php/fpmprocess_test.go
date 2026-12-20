package php

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"qoliber/magebox/internal/platform"
)

// shortTempDir returns a temporary directory with a short path: Unix socket
// paths are limited to about 104 bytes.
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "mbfpm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// startFakeMaster starts a process whose command line is that of the php-fpm
// master for configPath, and reaps it when it exits.
func startFakeMaster(t *testing.T, configPath string) int {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	cmd := exec.Command("bash", "-c", `exec -a "php-fpm: master process (`+configPath+`)" sleep 60`)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	want := "master process (" + configPath + ")"
	for i := 0; i < 50; i++ {
		if c, ok := processCommand(cmd.Process.Pid); ok && strings.Contains(c, want) {
			return cmd.Process.Pid
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("fake master did not start")
	return 0
}

func TestIsMasterCommand(t *testing.T) {
	conf := "/home/u/.magebox/php/php-fpm-8.3.conf"
	tests := []struct {
		cmd  string
		want bool
	}{
		{"php-fpm: master process (/home/u/.magebox/php/php-fpm-8.3.conf)", true},
		{"php-fpm: master process (/home/u/.magebox/php/php-fpm-8.3.conf)   ", true},
		{"php-fpm: master process (/home/u/.magebox/php/php-fpm-8.4.conf)", false},
		{"php-fpm: master process (/home/u/.magebox/php/isolated/shop-php8.3.conf)", false},
		{"php-fpm: pool shop", false},
		{"/usr/sbin/php-fpm8.3 -y /home/u/.magebox/php/php-fpm-8.3.conf", true},
		{"/usr/bin/sleep 60", false},
		{"/usr/lib/firefox/firefox", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := isMasterCommand(tt.cmd, conf); got != tt.want {
			t.Errorf("isMasterCommand(%q) = %v, want %v", tt.cmd, got, tt.want)
		}
	}
}

func TestFPMMasterRunning_StalePIDFile(t *testing.T) {
	dir := shortTempDir(t)
	m := fpmMaster{pidPath: filepath.Join(dir, "php-fpm.pid"), configPath: filepath.Join(dir, "php-fpm.conf")}

	// The PID of a live process that is not the master: this test
	if err := os.WriteFile(m.pidPath, []byte(strconv.Itoa(os.Getpid())), 0644); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.running(); ok {
		t.Fatal("running() = true for a PID file naming another process")
	}
	if _, err := os.Stat(m.pidPath); !os.IsNotExist(err) {
		t.Error("stale PID file was not removed")
	}

	// A PID that does not exist
	_ = os.WriteFile(m.pidPath, []byte("999999999\n"), 0644)
	if _, ok := m.running(); ok {
		t.Fatal("running() = true for a dead PID")
	}
}

func TestFPMMasterRunning_FindsMasterWithoutPIDFile(t *testing.T) {
	dir := shortTempDir(t)
	m := fpmMaster{pidPath: filepath.Join(dir, "php-fpm.pid"), configPath: filepath.Join(dir, "php-fpm.conf")}
	pid := startFakeMaster(t, m.configPath)

	got, ok := m.running()
	if !ok || got != pid {
		t.Fatalf("running() = %d, %v; want %d, true", got, ok, pid)
	}
	if filePID, err := readPIDFile(m.pidPath); err != nil || filePID != pid {
		t.Errorf("PID file = %d (%v), want %d", filePID, err, pid)
	}

	// A master for another configuration is not this one
	other := fpmMaster{pidPath: filepath.Join(dir, "other.pid"), configPath: filepath.Join(dir, "other.conf")}
	_ = os.WriteFile(other.pidPath, []byte(strconv.Itoa(pid)), 0644)
	if _, ok := other.running(); ok {
		t.Error("running() = true for another configuration's master")
	}
}

func TestFPMMasterStop_WaitsForExit(t *testing.T) {
	dir := shortTempDir(t)
	m := fpmMaster{pidPath: filepath.Join(dir, "php-fpm.pid"), configPath: filepath.Join(dir, "php-fpm.conf")}
	pid := startFakeMaster(t, m.configPath)
	_ = os.WriteFile(m.pidPath, []byte(strconv.Itoa(pid)), 0644)

	m.stop()
	if _, ok := m.running(); ok {
		t.Fatal("master still running after stop()")
	}
	if _, err := os.Stat(m.pidPath); !os.IsNotExist(err) {
		t.Error("PID file was not removed")
	}
}

func TestFPMMasterStop_LeavesUnrelatedProcess(t *testing.T) {
	dir := shortTempDir(t)
	m := fpmMaster{pidPath: filepath.Join(dir, "php-fpm.pid"), configPath: filepath.Join(dir, "php-fpm.conf")}

	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	_ = os.WriteFile(m.pidPath, []byte(strconv.Itoa(cmd.Process.Pid)), 0644)

	m.stop()
	if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatal("stop() signaled a process that is not the master")
	}
}

func TestPoolSocketPaths(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "a.conf"), []byte("[a]\nuser = u\nlisten = /run/a-php8.3.sock\nlisten.owner = u\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "b.conf"), []byte("[b]\n  listen=/run/b-php8.3.sock  \n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "tcp.conf"), []byte("[c]\nlisten = 127.0.0.1:9000\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("listen = /run/ignored.sock\n"), 0644)

	got := poolSocketPaths(dir)
	want := []string{"/run/a-php8.3.sock", "/run/b-php8.3.sock"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("poolSocketPaths() = %v, want %v", got, want)
	}
}

func TestClearSockets(t *testing.T) {
	dir := shortTempDir(t)
	live := filepath.Join(dir, "live.sock")
	stale := filepath.Join(dir, "stale.sock")
	keep := filepath.Join(dir, "shop-isolated-php8.3.sock")
	missing := filepath.Join(dir, "missing.sock")

	ln, err := net.Listen("unix", live)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	staleLn, err := net.Listen("unix", stale)
	if err != nil {
		t.Fatal(err)
	}
	staleLn.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = staleLn.Close()
	_ = os.WriteFile(keep, nil, 0644)

	inUse := clearSockets([]string{live, stale, missing})
	if len(inUse) != 1 || inUse[0] != live {
		t.Errorf("clearSockets() in use = %v, want [%s]", inUse, live)
	}
	for _, p := range []string{live, stale} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s was not removed", p)
		}
	}
	if _, err := os.Lstat(keep); err != nil {
		t.Error("a socket not passed in was removed")
	}
}

func TestWaitForSocket(t *testing.T) {
	dir := shortTempDir(t)
	path := filepath.Join(dir, "s.sock")
	if waitForSocket(path, 300*time.Millisecond) {
		t.Fatal("waitForSocket() = true with no listener")
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		ln, err := net.Listen("unix", path)
		if err != nil {
			return
		}
		t.Cleanup(func() { _ = ln.Close() })
	}()
	if !waitForSocket(path, 3*time.Second) {
		t.Fatal("waitForSocket() = false after a listener appeared")
	}
}

func TestRaiseChildFileLimit(t *testing.T) {
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		t.Skip(err)
	}
	want := lim.Max
	if want > maxFPMOpenFiles {
		want = maxFPMOpenFiles
	}

	raiseChildFileLimit()
	out, err := exec.Command("sh", "-c", "ulimit -n").Output()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.TrimSpace(string(out))
	if got != strconv.FormatUint(uint64(want), 10) && !(got == "unlimited" && want == lim.Max) {
		// macOS may refuse limits above kern.maxfilesperproc, in which case
		// children keep Go's own raised limit: still far above 1024
		if n, err := strconv.Atoi(got); err != nil || n <= 1024 {
			t.Errorf("child open-file limit = %s, want %d", got, want)
		}
	}
}

func TestFPMController_IsRunningRejectsStalePID(t *testing.T) {
	home := shortTempDir(t)
	p := &platform.Platform{Type: platform.Linux, LinuxDistro: platform.DistroFedora, HomeDir: home}
	c := NewFPMController(p, "8.3")
	_ = os.MkdirAll(filepath.Dir(c.getPIDPath()), 0755)
	_ = os.WriteFile(c.getPIDPath(), []byte(strconv.Itoa(os.Getpid())), 0644)

	if c.IsRunning() {
		t.Fatal("IsRunning() = true for a PID file naming another process")
	}
	// Reload must not signal that process: with no master it starts one,
	// which fails here without php-fpm, rather than reporting success
	if err := c.Reload(); err == nil {
		t.Error("Reload() succeeded with no master running")
	}
}

func TestTailLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	_ = os.WriteFile(path, []byte("one\n\ntwo\nthree\n\nfour\n"), 0644)
	if got := tailLines(path, 2); got != "three\nfour" {
		t.Errorf("tailLines() = %q", got)
	}
	if got := tailLines(filepath.Join(t.TempDir(), "none"), 2); got != "" {
		t.Errorf("tailLines() of a missing file = %q", got)
	}
}
