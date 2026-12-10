package main

import (
	"fmt"
	"os/exec"
	"runtime"

	"github.com/spf13/cobra"

	"qoliber/magebox/internal/cli"
	"qoliber/magebox/internal/project"
)

var openCmd = &cobra.Command{
	Use:   "open [worktree]",
	Short: "Open project in browser",
	Long: "Starts the project if not already running, then opens the first domain from .magebox.yaml in the default browser.\n\n" +
		"With a worktree argument, MageBox opens .claude/worktrees/<worktree> (see 'magebox worktree create'), " +
		"after checking it is set up as an isolated project: missing dependencies, env.php, database or " +
		"search index are repaired. The Magento checks (setup:upgrade, app:config:import) only run when the " +
		"code or configuration changed since they last passed.",
	Args:         cobra.MaximumNArgs(1),
	RunE:         runOpen,
	SilenceUsage: true,
}

func init() {
	rootCmd.AddCommand(openCmd)
}

func runOpen(cmd *cobra.Command, args []string) error {
	cwd, err := getCwd()
	if err != nil {
		return err
	}

	if len(args) == 1 {
		return openWorktree(args[0])
	}

	return openProject(cwd)
}

// openProject ensures the project at projectPath is running and opens its first
// domain in the default browser.
func openProject(projectPath string) error {
	cfg, ok := loadProjectConfig(projectPath)
	if !ok {
		return nil
	}

	if len(cfg.Domains) == 0 {
		cli.PrintError("No domains configured in .magebox.yaml")
		return nil
	}

	p, err := getPlatform()
	if err != nil {
		return err
	}

	mgr := project.NewManager(p)
	if !projectFullyRunning(mgr, projectPath) {
		if err := startProject(mgr, projectPath, true); err != nil {
			return err
		}
		fmt.Println()
	}

	domain := cfg.Domains[0]
	scheme := "https"
	if !domain.IsSSLEnabled() {
		scheme = "http"
	}
	url := fmt.Sprintf("%s://%s", scheme, domain.Host)

	cli.PrintInfo("Opening %s", cli.URL(url))

	var browser *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		browser = exec.Command("open", url)
	default:
		browser = exec.Command("xdg-open", url)
	}

	return browser.Start()
}

// projectFullyRunning reports whether all essential services for the project
// are running. Optional debug tooling (xdebug, blackfire) is ignored: those
// being disabled is a normal state and should not trigger a start.
func projectFullyRunning(mgr *project.Manager, projectPath string) bool {
	status, err := mgr.Status(projectPath)
	if err != nil {
		return false
	}
	for name, svc := range status.Services {
		if name == "xdebug" || name == "blackfire" {
			continue
		}
		if !svc.IsRunning {
			return false
		}
	}
	return true
}
