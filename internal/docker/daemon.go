package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"qoliber/magebox/internal/platform"
)

const (
	// daemonProbeTimeout bounds one "docker info": it can hang while a
	// provider is still booting its VM.
	daemonProbeTimeout = 10 * time.Second
	// daemonReadyTimeout is how long a started provider gets to answer.
	daemonReadyTimeout = 90 * time.Second
)

var rootlessSocket = regexp.MustCompile(`^/run/user/\d+/docker\.sock$`)

// Daemon makes sure the Docker daemon that the docker CLI talks to is running.
type Daemon struct {
	goos    string
	homeDir string
	timeout time.Duration
	poll    time.Duration
	socket  func() string
	canSudo func() bool
	probe   func() error
	start   func(launcher) error

	failure error // result of an earlier failed Ensure
}

// launcher describes how to start the Docker provider behind a socket.
type launcher struct {
	name      string
	command   []string
	needsRoot bool
}

// NewDaemon creates a Daemon for the active Docker context.
func NewDaemon() *Daemon {
	homeDir, _ := os.UserHomeDir()
	return &Daemon{
		goos:    runtime.GOOS,
		homeDir: homeDir,
		timeout: daemonReadyTimeout,
		poll:    500 * time.Millisecond,
		socket:  activeDaemonSocket,
		canSudo: platform.CanRunSudo,
		probe:   probeDaemon,
		start:   runLauncher,
	}
}

// Ensure starts the active Docker provider when the daemon does not answer,
// and waits until it does. Only the provider the docker CLI points at is
// started, never another one that happens to be installed. A failure is
// remembered, so callers that loop over projects do not wait for each of them.
func (d *Daemon) Ensure() error {
	if d.failure != nil {
		return d.failure
	}
	d.failure = d.ensure()
	return d.failure
}

func (d *Daemon) ensure() error {
	err := d.probe()
	if err == nil {
		return nil
	}
	if errors.Is(err, exec.ErrNotFound) {
		return errors.New("the docker command is not installed")
	}
	if strings.Contains(strings.ToLower(err.Error()), "permission denied") {
		return errors.New("this user cannot reach the Docker socket; add yourself to the docker group, then log out and back in: sudo usermod -aG docker $USER")
	}

	socket := d.socket()
	l, ok := launcherFor(d.goos, d.homeDir, socket)
	if !ok {
		return fmt.Errorf("Docker at %s is not reachable, and MageBox does not know how to start it", socket)
	}
	if l.needsRoot && !d.canSudo() {
		return fmt.Errorf("Docker is not running; start it with: sudo %s", strings.Join(l.command, " "))
	}

	fmt.Printf("Docker is not running, starting %s...\n", l.name)
	if err := d.start(l); err != nil {
		return fmt.Errorf("Docker is not running and MageBox could not start %s: %w", l.name, err)
	}

	for deadline := time.Now().Add(d.timeout); time.Now().Before(deadline); time.Sleep(d.poll) {
		if d.probe() == nil {
			return nil
		}
	}
	return fmt.Errorf("%s was started but did not become ready within %s", l.name, d.timeout)
}

// launcherFor returns how to start the provider that owns the given socket.
func launcherFor(goos, homeDir, socket string) (launcher, bool) {
	if goos != "darwin" {
		switch {
		case socket == "/var/run/docker.sock", socket == "/run/docker.sock":
			return launcher{name: "Docker", command: []string{"systemctl", "start", "docker"}, needsRoot: true}, true
		case rootlessSocket.MatchString(socket):
			return launcher{name: "Docker", command: []string{"systemctl", "--user", "start", "docker"}}, true
		case socket == filepath.Join(homeDir, ".docker", "desktop", "docker.sock"):
			return launcher{name: "Docker Desktop", command: []string{"systemctl", "--user", "start", "docker-desktop"}}, true
		}
		return launcher{}, false
	}

	// -g keeps the provider's window from taking focus
	app := func(name, bundle string) (launcher, bool) {
		return launcher{name: name, command: []string{"open", "-g", "-a", bundle}}, true
	}
	switch socket {
	case filepath.Join(homeDir, ".orbstack", "run", "docker.sock"):
		return app("OrbStack", "OrbStack")
	case "/var/run/docker.sock", filepath.Join(homeDir, ".docker", "run", "docker.sock"):
		return app("Docker Desktop", "Docker")
	case filepath.Join(homeDir, ".rd", "docker.sock"):
		return app("Rancher Desktop", "Rancher Desktop")
	}

	// Colima and Lima have one directory per profile or instance
	if ok, _ := filepath.Match(filepath.Join(homeDir, ".colima", "*", "docker.sock"), socket); ok {
		return launcher{name: "Colima", command: []string{"colima", "start", filepath.Base(filepath.Dir(socket))}}, true
	}
	if ok, _ := filepath.Match(filepath.Join(homeDir, ".lima", "*", "sock", "docker.sock"), socket); ok {
		return launcher{name: "Lima", command: []string{"limactl", "start", filepath.Base(filepath.Dir(filepath.Dir(socket)))}}, true
	}
	return launcher{}, false
}

// activeDaemonSocket returns the socket the docker CLI uses. Providers other
// than Docker Desktop link /var/run/docker.sock to their own socket, so the
// link is followed to find the real owner.
func activeDaemonSocket() string {
	socket := NewProviderManager().GetActiveSocket()
	if target, err := os.Readlink(socket); err == nil && filepath.IsAbs(target) {
		return target
	}
	return socket
}

// probeDaemon returns nil when the Docker daemon answers.
func probeDaemon() error {
	ctx, cancel := context.WithTimeout(context.Background(), daemonProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "info")
	cmd.WaitDelay = time.Second
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

// runLauncher runs the start command. Its output goes straight to the terminal:
// "colima start" takes minutes the first time, and leaves background processes
// behind that would keep a pipe open.
func runLauncher(l launcher) error {
	command := l.command
	if l.needsRoot && os.Geteuid() != 0 {
		command = append([]string{"sudo"}, command...)
	}
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
