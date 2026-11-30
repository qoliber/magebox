package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"qoliber/magebox/internal/config"
	"qoliber/magebox/internal/magerunwrapper"
)

var magerunResolveProjectDir string

var magerunResolveCmd = &cobra.Command{
	Use:    "magerun-resolve",
	Hidden: true,
	Short:  "Resolve and ensure the correct n98-magerun2 phar is available",
	RunE:   runMagerunResolve,
}

func init() {
	magerunResolveCmd.Flags().StringVar(&magerunResolveProjectDir, "project-dir", "", "Project directory containing composer.lock")
	rootCmd.AddCommand(magerunResolveCmd)
}

func runMagerunResolve(_ *cobra.Command, _ []string) error {
	p, err := getPlatform()
	if err != nil {
		return err
	}

	mgr := magerunwrapper.NewManager(p)
	pharPath, err := mgr.Resolve(magerunwrapper.ResolveOptions{
		ProjectDir:     magerunResolveProjectDir,
		PHPVersion:     magerunPHPVersion(magerunResolveProjectDir, p.MageBoxDir()),
		MageBoxVersion: version,
	})
	if err != nil {
		return err
	}

	fmt.Println(pharPath)
	return nil
}

// magerunPHPVersion returns the PHP version the magerun2 wrapper will run the
// phar with: the project's configured version (including .magebox.local.yaml
// overrides), or otherwise whatever the MageBox php wrapper resolves to.
// Returns "" when it cannot be determined.
func magerunPHPVersion(projectDir, mageboxDir string) string {
	if projectDir != "" {
		if cfg, err := config.NewLoader(projectDir).Load(); err == nil && cfg.PHP != "" {
			return cfg.PHP
		}
	}

	phpBin := filepath.Join(mageboxDir, "bin", "php")
	if _, err := os.Stat(phpBin); err != nil {
		phpBin = "php"
	}
	out, err := exec.Command(phpBin, "-r", `echo PHP_MAJOR_VERSION . "." . PHP_MINOR_VERSION;`).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
