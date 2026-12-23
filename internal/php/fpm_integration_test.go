package php

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"qoliber/magebox/internal/platform"
)

// These tests run a real php-fpm master in a scratch home directory. They are
// opt-in: MAGEBOX_FPM_E2E=1, with php-fpm for MAGEBOX_FPM_E2E_PHP (default
// 8.3) installed where MageBox looks for it on Debian/Ubuntu.
func e2eController(t *testing.T, pools ...string) (*FPMController, map[string]string) {
	t.Helper()
	if os.Getenv("MAGEBOX_FPM_E2E") != "1" || runtime.GOOS != "linux" {
		t.Skip("set MAGEBOX_FPM_E2E=1 on Linux to run php-fpm end-to-end tests")
	}
	version := os.Getenv("MAGEBOX_FPM_E2E_PHP")
	if version == "" {
		version = "8.3"
	}
	// An unknown distro makes MageBox manage the master itself, never systemd
	p := &platform.Platform{Type: platform.Linux, LinuxDistro: platform.DistroUnknown, HomeDir: shortTempDir(t)}
	c := NewFPMController(p, version)
	if _, err := os.Stat(c.getBinaryPath()); err != nil {
		t.Skipf("php-fpm not found at %s", c.getBinaryPath())
	}
	t.Cleanup(func() { _ = c.Stop() })

	if err := os.MkdirAll(c.getPoolsDir(), 0755); err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Dir(c.getPIDPath())
	_ = os.MkdirAll(runDir, 0755)
	sockets := map[string]string{}
	for _, name := range pools {
		sock := filepath.Join(runDir, fmt.Sprintf("%s-php%s.sock", name, version))
		sockets[name] = sock
		conf := fmt.Sprintf("[%s]\nlisten = %s\npm = static\npm.max_children = 1\n", name, sock)
		if err := os.WriteFile(filepath.Join(c.getPoolsDir(), name+".conf"), []byte(conf), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return c, sockets
}

// listen serves a Unix socket until the test ends, as another process would.
func listen(t *testing.T, path string) {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
}

func masterPID(t *testing.T, c *FPMController) int {
	t.Helper()
	pid, ok := c.master().running()
	if !ok {
		t.Fatal("master not running")
	}
	return pid
}

func TestE2E_StalePIDFileDoesNotHideAStoppedMaster(t *testing.T) {
	c, socks := e2eController(t, "shop")

	// After a reboot the PID file names an unrelated live process
	other := exec.Command("sleep", "60")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	_ = os.WriteFile(c.getPIDPath(), []byte(strconv.Itoa(other.Process.Pid)), 0644)

	if err := c.EnsureServing(socks["shop"]); err != nil {
		t.Fatal(err)
	}
	if !socketAccepts(socks["shop"]) {
		t.Fatal("pool socket does not accept connections")
	}
	if other.Process.Signal(syscall.Signal(0)) != nil {
		t.Fatal("the unrelated process was signaled")
	}
}

func TestE2E_TakenSocketDoesNotStopOtherPools(t *testing.T) {
	c, socks := e2eController(t, "a", "b", "c")

	// Without MageBox clearing the path, php-fpm refuses every pool
	listen(t, socks["b"])
	out, err := exec.Command(c.getBinaryPath(), "-y", mustConfig(t, c)).CombinedOutput()
	if err == nil {
		c.master().stop()
		t.Fatalf("php-fpm started with a taken socket; the premise no longer holds:\n%s", out)
	}
	if !strings.Contains(string(out), "already listen") {
		t.Logf("php-fpm refused to start, with: %s", out)
	}
	if socketAccepts(socks["a"]) {
		t.Fatal("pool a serves although php-fpm refused to start")
	}

	if err := c.EnsureServing(socks["a"]); err != nil {
		t.Fatal(err)
	}
	for name, sock := range socks {
		if !socketAccepts(sock) {
			t.Errorf("pool %s does not accept connections", name)
		}
	}
}

func TestE2E_SharedStartKeepsIsolatedSockets(t *testing.T) {
	c, socks := e2eController(t, "shop")
	isolated := filepath.Join(filepath.Dir(c.getPIDPath()), fmt.Sprintf("other-isolated-php%s.sock", c.version))
	listen(t, isolated)

	if err := c.EnsureServing(socks["shop"]); err != nil {
		t.Fatal(err)
	}
	if !socketAccepts(isolated) {
		t.Fatal("starting the shared master removed an isolated master's socket")
	}
}

func TestE2E_RestartKeepsSockets(t *testing.T) {
	c, socks := e2eController(t, "shop")
	if err := c.EnsureServing(socks["shop"]); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		before := masterPID(t, c)
		if err := c.Restart(); err != nil {
			t.Fatal(err)
		}
		if !waitForSocket(socks["shop"], 5*time.Second) {
			t.Fatalf("restart %d: socket gone after restart", i+1)
		}
		// The old master, exiting, must not have removed the new one's socket
		time.Sleep(300 * time.Millisecond)
		if !socketAccepts(socks["shop"]) {
			t.Fatalf("restart %d: socket removed after the new master started", i+1)
		}
		if after := masterPID(t, c); after == before {
			t.Fatalf("restart %d: master was not restarted", i+1)
		}
	}
}

func TestE2E_MasterGetsOpenFileLimit(t *testing.T) {
	c, socks := e2eController(t, "shop")
	if err := c.EnsureServing(socks["shop"]); err != nil {
		t.Fatal(err)
	}
	var lim syscall.Rlimit
	_ = syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim)
	want := lim.Max
	if want > maxFPMOpenFiles {
		want = maxFPMOpenFiles
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/limits", masterPID(t, c)))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "Max open files") {
			fields := strings.Fields(line)
			if fields[3] != strconv.FormatUint(uint64(want), 10) {
				t.Fatalf("master soft open-file limit = %s, want %d (%s)", fields[3], want, line)
			}
			return
		}
	}
	t.Fatal("no open-file limit in /proc limits")
}

func TestE2E_DeadMasterIsRestarted(t *testing.T) {
	c, socks := e2eController(t, "shop")
	if err := c.EnsureServing(socks["shop"]); err != nil {
		t.Fatal(err)
	}
	// The master dies without cleaning up, as with SIGKILL or EMFILE
	pid := masterPID(t, c)
	_ = syscall.Kill(pid, syscall.SIGKILL)
	waitForExit(pid, 5*time.Second)

	if err := c.EnsureServing(socks["shop"]); err != nil {
		t.Fatal(err)
	}
	if !socketAccepts(socks["shop"]) {
		t.Fatal("pool socket does not accept connections")
	}
}

func mustConfig(t *testing.T, c *FPMController) string {
	t.Helper()
	if err := c.GenerateConfig(); err != nil {
		t.Fatal(err)
	}
	return c.getConfigPath()
}
