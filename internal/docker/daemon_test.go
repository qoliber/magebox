package docker

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLauncherFor(t *testing.T) {
	const home = "/Users/dev"
	tests := []struct {
		name    string
		goos    string
		socket  string
		want    string
		command []string
	}{
		{"orbstack", "darwin", home + "/.orbstack/run/docker.sock", "OrbStack", []string{"open", "-g", "-a", "OrbStack"}},
		{"docker desktop default socket", "darwin", "/var/run/docker.sock", "Docker Desktop", []string{"open", "-g", "-a", "Docker"}},
		{"docker desktop user socket", "darwin", home + "/.docker/run/docker.sock", "Docker Desktop", []string{"open", "-g", "-a", "Docker"}},
		{"rancher", "darwin", home + "/.rd/docker.sock", "Rancher Desktop", []string{"open", "-g", "-a", "Rancher Desktop"}},
		{"colima", "darwin", home + "/.colima/default/docker.sock", "Colima", []string{"colima", "start", "default"}},
		{"colima profile", "darwin", home + "/.colima/work/docker.sock", "Colima", []string{"colima", "start", "work"}},
		{"lima", "darwin", home + "/.lima/default/sock/docker.sock", "Lima", []string{"limactl", "start", "default"}},
		{"linux system daemon", "linux", "/var/run/docker.sock", "Docker", []string{"systemctl", "start", "docker"}},
		{"linux rootless", "linux", "/run/user/1000/docker.sock", "Docker", []string{"systemctl", "--user", "start", "docker"}},
		{"linux docker desktop", "linux", home + "/.docker/desktop/docker.sock", "Docker Desktop", []string{"systemctl", "--user", "start", "docker-desktop"}},
		{"unknown socket", "darwin", "/tmp/other.sock", "", nil},
		{"remote", "darwin", "tcp://10.0.0.5:2375", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := launcherFor(tt.goos, home, tt.socket)
			if ok != (tt.command != nil) {
				t.Fatalf("launcherFor() ok = %v", ok)
			}
			if got.name != tt.want || !reflect.DeepEqual(got.command, tt.command) {
				t.Errorf("launcherFor() = %q %v, want %q %v", got.name, got.command, tt.want, tt.command)
			}
			if wantRoot := tt.name == "linux system daemon"; got.needsRoot != wantRoot {
				t.Errorf("needsRoot = %v, want %v", got.needsRoot, wantRoot)
			}
		})
	}
}

func TestDaemonEnsure(t *testing.T) {
	const orbstack = "/Users/dev/.orbstack/run/docker.sock"
	down := errors.New("Cannot connect to the Docker daemon")

	tests := []struct {
		name       string
		socket     string
		goos       string
		probeErr   error // until the provider has been started
		startErr   error
		neverReady bool
		noSudo     bool
		wantStarts int
		wantErr    string
	}{
		{name: "already running", socket: orbstack},
		{name: "starts the active provider", socket: orbstack, probeErr: down, wantStarts: 1},
		{name: "remote daemon is left alone", socket: "tcp://10.0.0.5:2375", probeErr: down, wantErr: "tcp://10.0.0.5:2375"},
		{name: "unknown socket is left alone", socket: "/tmp/x.sock", probeErr: down, wantErr: "/tmp/x.sock"},
		{name: "permission denied is not a stopped daemon", socket: orbstack, probeErr: errors.New("permission denied"), wantErr: "docker group"},
		{name: "start command fails", socket: orbstack, probeErr: down, startErr: errors.New("exit status 1"), wantStarts: 1, wantErr: "could not start OrbStack"},
		{name: "never becomes ready", socket: orbstack, probeErr: down, neverReady: true, wantStarts: 1, wantErr: "did not become ready"},
		{name: "linux without sudo", goos: "linux", socket: "/var/run/docker.sock", probeErr: down, noSudo: true, wantErr: "sudo systemctl start docker"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			starts := 0
			d := &Daemon{
				goos:    "darwin",
				homeDir: "/Users/dev",
				timeout: 20 * time.Millisecond,
				poll:    time.Millisecond,
				socket:  func() string { return tt.socket },
				canSudo: func() bool { return !tt.noSudo },
				probe: func() error {
					if starts > 0 && !tt.neverReady {
						return nil
					}
					return tt.probeErr
				},
				start: func(launcher) error { starts++; return tt.startErr },
			}
			if tt.goos != "" {
				d.goos = tt.goos
			}

			// A second call must not start or wait again: "start --all" calls
			// Ensure once per project.
			for i := 0; i < 2; i++ {
				err := d.Ensure()
				if tt.wantErr == "" && err != nil {
					t.Fatalf("Ensure() error = %v", err)
				}
				if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
					t.Fatalf("Ensure() error = %v, want it to contain %q", err, tt.wantErr)
				}
			}
			if starts != tt.wantStarts {
				t.Errorf("provider started %d times, want %d", starts, tt.wantStarts)
			}
		})
	}
}
