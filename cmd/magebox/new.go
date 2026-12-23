package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"qoliber/magebox/internal/cli"
	"qoliber/magebox/internal/config"
	"qoliber/magebox/internal/database"
	"qoliber/magebox/internal/docker"
	libconfig "qoliber/magebox/internal/lib/config"
	"qoliber/magebox/internal/nginx"
	"qoliber/magebox/internal/php"
	"qoliber/magebox/internal/platform"
	"qoliber/magebox/internal/project"
	"qoliber/magebox/internal/templates"
)

var newCmd = &cobra.Command{
	Use:   "new [directory]",
	Short: "Create a new Magento/MageOS project",
	Long: `Creates a new Magento or MageOS project with interactive setup wizard.

This command will guide you through:
  1. Selecting Magento or MageOS distribution
  2. Choosing the version to install
  3. Configuring Composer authentication
  4. Selecting PHP version
  5. Choosing services (MySQL, Redis, OpenSearch, etc.)
  6. Optional sample data installation
  7. Database setup

Quick Mode (--quick):
  Skip all questions and install MageOS with sensible defaults:
  - MageOS (latest stable, no auth required)
  - PHP 8.3, MySQL 8.0, Redis, OpenSearch
  - Sample data included
  - Domain: {directory}.test

Hyvä Theme (--hyva):
  Install the Hyvä theme alongside Magento/MageOS.
  Requires your Hyvä Private Packagist repository URL (prompted if not configured).

Example:
  magebox new mystore              # Interactive wizard
  magebox new mystore --quick      # Quick install with defaults + sample data
  magebox new mystore --quick --hyva  # Quick install with Hyvä theme
  magebox new . --quick            # Quick install in current directory`,
	Args: cobra.ExactArgs(1),
	RunE: runNew,
}

// New command flags
var (
	newQuick      bool
	newWithSample bool
	newHyva       bool
)

func init() {
	newCmd.Flags().BoolVarP(&newQuick, "quick", "q", false, "Quick install with defaults (MageOS + sample data)")
	newCmd.Flags().BoolVar(&newWithSample, "with-sample", false, "Include sample data (used with --quick)")
	newCmd.Flags().BoolVar(&newHyva, "hyva", false, "Install Hyvä theme")
	rootCmd.AddCommand(newCmd)
}

// MagentoVersion represents a Magento/MageOS version
type MagentoVersion struct {
	Name        string
	Version     string
	Package     string
	PHPVersions []string
	Default     bool
}

// Distribution types
const (
	DistMagento = "magento"
	DistMageOS  = "mageos"
)

// Service readiness configuration
const (
	// OpenSearchReadinessMaxRetries is the number of retries when waiting for OpenSearch
	OpenSearchReadinessMaxRetries = 30
	// OpenSearchReadinessRetryInterval is the time between readiness checks
	OpenSearchReadinessRetryInterval = 2 * time.Second
)

// Default service versions for quick install
const (
	DefaultPHPVersion        = "8.3"
	DefaultMySQLVersion      = "8.0"
	DefaultOpenSearchVersion = "2.19.4"
)

// Default database credentials
const (
	DefaultDBUser     = "root"
	DefaultDBPassword = "magebox"
)

// Default admin credentials for quick install
const (
	DefaultAdminUser     = "admin"
	DefaultAdminPassword = "admin123"
	DefaultAdminEmail    = "admin@example.com"
)

// Redis default ports and database numbers
const (
	RedisDefaultPort     = 6379
	RedisSessionDB       = 2
	RedisCacheDB         = 0
	RedisFullPageCacheDB = 1
)

// RabbitMQ defaults
const (
	RabbitMQDefaultPort = 5672
	RabbitMQDefaultUser = "guest"
	RabbitMQDefaultPass = "guest"
)

// loadVersions loads and converts versions from the config
func loadVersions(p *platform.Platform) (*libconfig.VersionsConfig, error) {
	return libconfig.LoadVersions(p.MageBoxDir())
}

// getMagentoVersions returns Magento versions from config
func getMagentoVersions(cfg *libconfig.VersionsConfig) []MagentoVersion {
	var versions []MagentoVersion
	for _, v := range cfg.GetMagentoVersions() {
		versions = append(versions, MagentoVersion{
			Name:        v.Name,
			Version:     v.Version,
			Package:     cfg.GetMagentoPackage(),
			PHPVersions: v.PHP,
			Default:     v.Default,
		})
	}
	return versions
}

// getMageOSVersions returns MageOS versions from config
func getMageOSVersions(cfg *libconfig.VersionsConfig) []MagentoVersion {
	var versions []MagentoVersion
	for _, v := range cfg.GetMageOSVersions() {
		versions = append(versions, MagentoVersion{
			Name:        v.Name,
			Version:     v.Version,
			Package:     cfg.GetMageOSPackage(),
			PHPVersions: v.PHP,
			Default:     v.Default,
		})
	}
	return versions
}

// findRealComposer finds the real composer binary, skipping our wrapper
func findRealComposer(p *platform.Platform) (string, error) {
	// Our wrapper is in ~/.magebox/bin/composer - we need to skip it
	wrapperDir := filepath.Join(p.MageBoxDir(), "bin")

	// Check common locations for composer.phar first
	pharLocations := []string{
		"/usr/local/bin/composer.phar",
		"/opt/homebrew/bin/composer.phar",
		filepath.Join(os.Getenv("HOME"), ".composer", "composer.phar"),
		filepath.Join(os.Getenv("HOME"), "composer.phar"),
	}

	for _, loc := range pharLocations {
		if _, err := os.Stat(loc); err == nil {
			return loc, nil
		}
	}

	// Search PATH for composer, but skip our wrapper directory
	pathEnv := os.Getenv("PATH")
	paths := strings.Split(pathEnv, string(os.PathListSeparator))

	for _, dir := range paths {
		// Skip our wrapper directory
		if dir == wrapperDir {
			continue
		}

		composerPath := filepath.Join(dir, "composer")
		if info, err := os.Stat(composerPath); err == nil && info.Mode()&0111 != 0 {
			// Check if it's a PHP file (not our bash wrapper)
			// Read first few bytes to check for PHP shebang or <?php
			content, err := os.ReadFile(composerPath)
			if err == nil && len(content) > 10 {
				header := string(content[:100])
				// Skip bash scripts
				if strings.HasPrefix(header, "#!/bin/bash") || strings.Contains(header, "# MageBox") {
					continue
				}
				// It's likely a PHP script or phar
				return composerPath, nil
			}
		}

		// Also check for composer.phar
		pharPath := filepath.Join(dir, "composer.phar")
		if _, err := os.Stat(pharPath); err == nil {
			return pharPath, nil
		}
	}

	return "", fmt.Errorf("composer not found in PATH (excluding MageBox wrapper)")
}

// runNew creates a new Magento/MageOS project with interactive setup
func runNew(cmd *cobra.Command, args []string) error {
	targetDir := args[0]
	reader := bufio.NewReader(os.Stdin)

	p, err := getPlatform()
	if err != nil {
		return err
	}

	// Load global config for TLD
	homeDir, _ := os.UserHomeDir()
	globalCfg, _ := config.LoadGlobalConfig(homeDir)
	tld := globalCfg.GetTLD()

	cli.PrintLogoSmall(version)
	fmt.Println()

	// Check prerequisites
	if !platform.CommandExists("composer") {
		cli.PrintError("Composer is not installed!")
		fmt.Println()
		cli.PrintInfo("Install Composer first:")
		fmt.Println("  curl -sS https://getcomposer.org/installer | php")
		fmt.Println("  sudo mv composer.phar /usr/local/bin/composer")
		return nil
	}

	// Quick mode - skip all questions, use sensible defaults
	if newQuick {
		return runNewQuick(targetDir, p)
	}

	// Load versions from config
	versionsCfg, err := loadVersions(p)
	if err != nil {
		return fmt.Errorf("failed to load versions config: %w", err)
	}

	cli.PrintTitle("Create New Magento/MageOS Project")
	fmt.Println()

	// Step 1: Choose distribution
	fmt.Println(cli.Header("Step 1: Choose Distribution"))
	fmt.Println()
	fmt.Println("  [1] Magento Open Source (Adobe)")
	fmt.Println("  [2] MageOS (Community Fork)")
	fmt.Println()
	fmt.Print("Select distribution [1]: ")

	distChoice, _ := reader.ReadString('\n')
	distChoice = strings.TrimSpace(distChoice)
	if distChoice == "" {
		distChoice = "1"
	}

	var distribution string
	var versions []MagentoVersion
	if distChoice == "2" {
		distribution = DistMageOS
		versions = getMageOSVersions(versionsCfg)
		fmt.Println("  → MageOS selected")
	} else {
		distribution = DistMagento
		versions = getMagentoVersions(versionsCfg)
		fmt.Println("  → Magento Open Source selected")
	}
	fmt.Println()

	// Step 2: Choose version
	fmt.Println(cli.Header("Step 2: Choose Version"))
	fmt.Println()
	defaultIdx := 0
	for i, v := range versions {
		marker := "  "
		if v.Default {
			marker = "→ "
			defaultIdx = i + 1
		}
		fmt.Printf("  [%d] %s%s\n", i+1, marker, v.Name)
	}
	fmt.Println()
	fmt.Printf("Select version [%d]: ", defaultIdx)

	versionChoice, _ := reader.ReadString('\n')
	versionChoice = strings.TrimSpace(versionChoice)
	if versionChoice == "" {
		versionChoice = fmt.Sprintf("%d", defaultIdx)
	}

	versionIdx := 0
	_, _ = fmt.Sscanf(versionChoice, "%d", &versionIdx)
	if versionIdx < 1 || versionIdx > len(versions) {
		versionIdx = defaultIdx
	}
	selectedVersion := versions[versionIdx-1]
	fmt.Printf("  → %s selected\n", selectedVersion.Name)
	fmt.Println()

	// Step 3: PHP Version
	fmt.Println(cli.Header("Step 3: PHP Version"))
	fmt.Println()
	fmt.Printf("  Compatible versions: %s\n", strings.Join(selectedVersion.PHPVersions, ", "))
	fmt.Println()
	for i, phpV := range selectedVersion.PHPVersions {
		marker := "  "
		if i == 0 {
			marker = "→ "
		}
		fmt.Printf("  [%d] %sPHP %s\n", i+1, marker, phpV)
	}
	fmt.Println()
	fmt.Print("Select PHP version [1]: ")

	phpChoice, _ := reader.ReadString('\n')
	phpChoice = strings.TrimSpace(phpChoice)
	if phpChoice == "" {
		phpChoice = "1"
	}

	phpIdx := 0
	_, _ = fmt.Sscanf(phpChoice, "%d", &phpIdx)
	if phpIdx < 1 || phpIdx > len(selectedVersion.PHPVersions) {
		phpIdx = 1
	}
	selectedPHP := selectedVersion.PHPVersions[phpIdx-1]
	fmt.Printf("  → PHP %s selected\n", selectedPHP)
	fmt.Println()

	// Check if PHP version is installed
	detector := php.NewDetector(p)
	phpVersion := detector.Detect(selectedPHP)
	if !phpVersion.Installed {
		cli.PrintWarning("PHP %s is not installed!", selectedPHP)
		fmt.Printf("  Install: %s\n", cli.Command(p.PHPInstallCommand(selectedPHP)))
		fmt.Println()
		fmt.Print("Continue anyway? [y/N]: ")
		continueChoice, _ := reader.ReadString('\n')
		if strings.ToLower(strings.TrimSpace(continueChoice)) != "y" {
			return nil
		}
	}

	// Step 4: Composer Authentication (for Magento only)
	var composerUser, composerPass string
	if distribution == DistMagento {
		fmt.Println(cli.Header("Step 4: Composer Authentication"))
		fmt.Println()
		fmt.Println("  Magento requires authentication keys from marketplace.magento.com")
		fmt.Println("  Get your keys at: " + cli.URL("https://marketplace.magento.com/customer/accessKeys/"))
		fmt.Println()

		// Check for existing auth.json
		homeDir, _ := os.UserHomeDir()
		authFile := filepath.Join(homeDir, ".composer", "auth.json")
		hasAuth := false
		if _, err := os.Stat(authFile); err == nil {
			// Check if repo.magento.com exists in auth.json
			authContent, _ := os.ReadFile(authFile)
			if strings.Contains(string(authContent), "repo.magento.com") {
				hasAuth = true
				fmt.Println("  " + cli.Success("✓") + " Found existing Composer authentication")
			}
		}

		if !hasAuth {
			fmt.Print("Public Key (username): ")
			composerUser, _ = reader.ReadString('\n')
			composerUser = strings.TrimSpace(composerUser)

			fmt.Print("Private Key (password): ")
			composerPass, _ = reader.ReadString('\n')
			composerPass = strings.TrimSpace(composerPass)

			if composerUser == "" || composerPass == "" {
				cli.PrintError("Composer keys are required for Magento installation")
				return nil
			}
		}
		fmt.Println()
	} else {
		fmt.Println(cli.Header("Step 4: Composer Authentication"))
		fmt.Println()
		fmt.Println("  " + cli.Success("✓") + " MageOS does not require authentication keys")
		fmt.Println()
	}

	// Step 5: Services
	fmt.Println(cli.Header("Step 5: Database & Services"))
	fmt.Println()

	// MySQL version
	fmt.Println("  Database:")
	fmt.Println("  [1] → MySQL 8.0 (recommended)")
	fmt.Println("  [2]   MySQL 8.4")
	fmt.Println("  [3]   MariaDB 10.6")
	fmt.Println("  [4]   MariaDB 11.4")
	fmt.Println()
	fmt.Print("Select database [1]: ")

	dbChoice, _ := reader.ReadString('\n')
	dbChoice = strings.TrimSpace(dbChoice)
	if dbChoice == "" {
		dbChoice = "1"
	}

	var dbService, dbVersion string
	switch dbChoice {
	case "2":
		dbService, dbVersion = "mysql", "8.4"
	case "3":
		dbService, dbVersion = "mariadb", "10.6"
	case "4":
		dbService, dbVersion = "mariadb", "11.4"
	default:
		dbService, dbVersion = "mysql", "8.0"
	}
	fmt.Printf("  → %s %s selected\n", titleCase(dbService), dbVersion)
	fmt.Println()

	// Search engine
	fmt.Println("  Search Engine:")
	fmt.Println("  [1] → OpenSearch 2.19 (recommended)")
	fmt.Println("  [2]   Elasticsearch 8.11")
	fmt.Println("  [3]   None (use MySQL for catalog search)")
	fmt.Println()
	fmt.Print("Select search engine [1]: ")

	searchChoice, _ := reader.ReadString('\n')
	searchChoice = strings.TrimSpace(searchChoice)
	if searchChoice == "" {
		searchChoice = "1"
	}

	var searchEngine, searchVersion string
	switch searchChoice {
	case "2":
		searchEngine, searchVersion = "elasticsearch", "8.11"
	case "3":
		searchEngine, searchVersion = "", ""
	default:
		searchEngine, searchVersion = "opensearch", "2.19.4"
	}
	if searchEngine != "" {
		fmt.Printf("  → %s %s selected\n", titleCase(searchEngine), searchVersion)
	} else {
		fmt.Println("  → No search engine (MySQL search)")
	}
	fmt.Println()

	// Additional services
	fmt.Println("  Additional Services:")
	fmt.Println("  Cache service:")
	fmt.Println("  [1] → Redis (default)")
	fmt.Println("  [2]   Valkey")
	fmt.Println("  [3]   None")
	fmt.Print("  Choose [1]: ")
	cacheChoice, _ := reader.ReadString('\n')
	cacheChoice = strings.TrimSpace(cacheChoice)
	var enableRedis, enableValkey bool
	switch cacheChoice {
	case "2":
		enableValkey = true
		fmt.Println("  → Valkey selected")
	case "3":
		fmt.Println("  → No cache service")
	default:
		enableRedis = true
		fmt.Println("  → Redis selected")
	}
	fmt.Println()

	fmt.Print("  Enable RabbitMQ? [y/N]: ")
	rabbitChoice, _ := reader.ReadString('\n')
	enableRabbitMQ := strings.ToLower(strings.TrimSpace(rabbitChoice)) == "y"

	// Mailpit is always enabled by default for email testing
	enableMailpit := true
	fmt.Println("  Mailpit (email testing): enabled by default")

	// Step 6: Sample Data
	fmt.Println(cli.Header("Step 6: Sample Data"))
	fmt.Println()
	fmt.Println("  Sample data includes demo products, categories, and CMS content.")
	fmt.Print("  Install sample data? [y/N]: ")
	sampleChoice, _ := reader.ReadString('\n')
	installSampleData := strings.ToLower(strings.TrimSpace(sampleChoice)) == "y"
	fmt.Println()

	// Step 7: Project Details
	fmt.Println(cli.Header("Step 7: Project Details"))
	fmt.Println()

	// Determine project name from directory
	var projectDir string
	cleanTarget := filepath.Clean(targetDir)
	if cleanTarget == "." {
		projectDir, _ = os.Getwd()
	} else {
		if filepath.IsAbs(cleanTarget) {
			projectDir = cleanTarget
		} else {
			cwd, _ := os.Getwd()
			projectDir = filepath.Join(cwd, cleanTarget)
		}
	}
	projectName := config.ProjectNameFrom(filepath.Base(projectDir))

	fmt.Printf("  Project directory: %s\n", cli.Highlight(projectDir))
	for {
		fmt.Printf("  Project name [%s]: ", projectName)
		nameInput, readErr := reader.ReadString('\n')
		nameInput = strings.TrimSpace(nameInput)
		if nameInput == "" {
			break
		}
		if config.ValidProjectName(nameInput) {
			projectName = nameInput
			break
		}
		if readErr != nil {
			return fmt.Errorf("project name %q is not valid, %s", nameInput, config.ProjectNameRule)
		}
		cli.PrintWarning("%q is not valid, %s", nameInput, config.ProjectNameRule)
	}

	// Domain
	defaultDomain := projectName + "." + tld
	fmt.Printf("  Domain [%s]: ", defaultDomain)
	domainInput, _ := reader.ReadString('\n')
	domainInput = strings.TrimSpace(domainInput)
	if domainInput == "" {
		domainInput = defaultDomain
	}
	fmt.Println()

	// Summary
	fmt.Println(cli.Header("Summary"))
	fmt.Println()
	fmt.Printf("  Distribution:    %s\n", cli.Highlight(distribution))
	fmt.Printf("  Version:         %s\n", cli.Highlight(selectedVersion.Version))
	fmt.Printf("  PHP:             %s\n", cli.Highlight(selectedPHP))
	fmt.Printf("  Database:        %s %s\n", cli.Highlight(dbService), cli.Highlight(dbVersion))
	if searchEngine != "" {
		fmt.Printf("  Search:          %s %s\n", cli.Highlight(searchEngine), cli.Highlight(searchVersion))
	}
	if enableValkey {
		fmt.Printf("  Cache:           %s\n", cli.Highlight("Valkey"))
	} else {
		fmt.Printf("  Cache:           %s\n", cli.Status(enableRedis))
	}
	fmt.Printf("  RabbitMQ:        %s\n", cli.Status(enableRabbitMQ))
	fmt.Printf("  Mailpit:         %s\n", cli.Status(enableMailpit))
	fmt.Printf("  Sample Data:     %s\n", cli.Status(installSampleData))
	if newHyva {
		fmt.Printf("  Hyvä Theme:      %s\n", cli.Status(true))
	}
	fmt.Printf("  Project:         %s\n", cli.Highlight(projectName))
	fmt.Printf("  Domain:          %s\n", cli.URL("https://"+domainInput))
	fmt.Println()

	fmt.Print("Proceed with installation? [Y/n]: ")
	proceedChoice, _ := reader.ReadString('\n')
	if strings.ToLower(strings.TrimSpace(proceedChoice)) == "n" {
		fmt.Println("Installation canceled.")
		return nil
	}
	fmt.Println()

	// Get the correct PHP binary and composer path for this version
	phpBin := p.PHPBinary(selectedPHP)
	composerPath, err := findRealComposer(p)
	if err != nil {
		return fmt.Errorf("composer not found: %w", err)
	}

	// Check Hyvä Composer repository URL if --hyva is set
	composerWrapperPath := filepath.Join(p.MageBoxDir(), "bin", "composer")
	var hyvaRepoURL string
	if newHyva {
		var err error
		hyvaRepoURL, err = ensureHyvaRepoURL(composerWrapperPath)
		if err != nil {
			return err
		}
		if hyvaRepoURL == "" {
			return nil
		}
	}

	// Set up Composer auth if needed (use explicit PHP to avoid shebang issues)
	if composerUser != "" && composerPass != "" {
		cli.PrintInfo("Configuring Composer authentication...")
		authCmd := exec.Command(phpBin, composerPath, "config", "--global", "http-basic.repo.magento.com", composerUser, composerPass)
		if err := authCmd.Run(); err != nil {
			cli.PrintWarning("Failed to configure Composer auth: %v", err)
		}
	}

	// Create project directory and .magebox.yaml first so our wrapper uses correct PHP
	cli.PrintTitle("Installing %s", selectedVersion.Name)
	fmt.Println()

	// Step 1: Create directory and .magebox.yaml
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		return fmt.Errorf("failed to create project directory: %w", err)
	}

	// Create .magebox.yaml with PHP version so our wrapper uses it
	cli.PrintInfo("Creating MageBox configuration...")

	mageboxConfig := fmt.Sprintf(`name: %s
domains:
  - host: %s
    root: pub
    ssl: true
php: "%s"
services:
`, projectName, domainInput, selectedPHP)

	// Add database
	if dbService == "mysql" {
		mageboxConfig += fmt.Sprintf("  mysql: \"%s\"\n", dbVersion)
	} else {
		mageboxConfig += fmt.Sprintf("  mariadb: \"%s\"\n", dbVersion)
	}

	// Add search
	if searchEngine == "opensearch" {
		mageboxConfig += fmt.Sprintf("  opensearch:\n    version: \"%s\"\n    memory: \"2g\"\n", searchVersion)
	} else if searchEngine == "elasticsearch" {
		mageboxConfig += fmt.Sprintf("  elasticsearch:\n    version: \"%s\"\n    memory: \"2g\"\n", searchVersion)
	}

	// Add cache service
	if enableValkey {
		mageboxConfig += "  valkey: true\n"
	} else if enableRedis {
		mageboxConfig += "  redis: true\n"
	}
	if enableRabbitMQ {
		mageboxConfig += "  rabbitmq: true\n"
	}
	if enableMailpit {
		mageboxConfig += "  mailpit: true\n"
	}

	// Add common commands
	mageboxConfig += `
commands:
  setup:
    description: "Run Magento setup"
    run: "php bin/magento setup:upgrade && php bin/magento cache:flush"
  reindex:
    description: "Reindex all indexes"
    run: "php bin/magento indexer:reindex"
  deploy:
    description: "Deploy static content"
    run: "php bin/magento setup:static-content:deploy -f"
  cache:
    description: "Flush all caches"
    run: "php bin/magento cache:flush"
`

	mageboxFile := filepath.Join(projectDir, config.ConfigFileName)
	if err := os.WriteFile(mageboxFile, []byte(mageboxConfig), 0644); err != nil {
		cli.PrintWarning("Failed to create %s file: %v", config.ConfigFileName, err)
	} else {
		fmt.Printf("  Created %s\n", cli.Highlight(config.ConfigFileName))
	}

	// Step 2: Initialize composer.json and install Magento
	fmt.Println()
	cli.PrintInfo("Installing Magento via Composer...")
	fmt.Printf("  Using PHP %s: %s\n", selectedPHP, phpBin)

	// Create composer.json from proper template
	var composerJSON []byte
	if distribution == DistMageOS {
		composerJSON, err = templates.GenerateMageOSComposerJSON(projectName, selectedVersion.Version)
	} else {
		composerJSON, err = templates.GenerateMagentoComposerJSON(projectName, selectedVersion.Version)
	}
	if err != nil {
		return fmt.Errorf("failed to generate composer.json: %w", err)
	}

	composerJSONFile := filepath.Join(projectDir, "composer.json")
	if err := os.WriteFile(composerJSONFile, composerJSON, 0644); err != nil {
		return fmt.Errorf("failed to create composer.json: %w", err)
	}

	// Run composer install using our wrapper (which reads .magebox.yaml for PHP version)
	wrapperPath := filepath.Join(p.MageBoxDir(), "bin", "composer")
	compInstallCmd := exec.Command(wrapperPath, "install")
	compInstallCmd.Dir = projectDir
	compInstallCmd.Stdout = os.Stdout
	compInstallCmd.Stderr = os.Stderr
	compInstallCmd.Stdin = os.Stdin

	if err := compInstallCmd.Run(); err != nil {
		cli.PrintError("Composer install failed: %v", err)
		return err
	}
	fmt.Println()

	// Install sample data if requested
	if installSampleData {
		fmt.Println()
		cli.PrintInfo("Installing sample data...")

		// Use our wrapper which reads .magebox.yaml for PHP version
		sampleCmd := exec.Command(wrapperPath, "require",
			"magento/module-bundle-sample-data",
			"magento/module-catalog-sample-data", "magento/module-catalog-rule-sample-data",
			"magento/module-cms-sample-data", "magento/module-configurable-sample-data",
			"magento/module-customer-sample-data", "magento/module-downloadable-sample-data",
			"magento/module-grouped-sample-data", "magento/module-msrp-sample-data",
			"magento/module-offline-shipping-sample-data", "magento/module-product-links-sample-data",
			"magento/module-review-sample-data", "magento/module-sales-rule-sample-data",
			"magento/module-sales-sample-data", "magento/module-swatches-sample-data",
			"magento/module-tax-sample-data", "magento/module-theme-sample-data",
			"magento/module-widget-sample-data", "magento/module-wishlist-sample-data",
			"magento/sample-data-media", "--no-update")
		sampleCmd.Dir = projectDir
		sampleCmd.Stdout = os.Stdout
		sampleCmd.Stderr = os.Stderr

		if err := sampleCmd.Run(); err != nil {
			cli.PrintWarning("Sample data require failed: %v", err)
		}

		// Run composer update
		updateCmd := exec.Command(wrapperPath, "update")
		updateCmd.Dir = projectDir
		updateCmd.Stdout = os.Stdout
		updateCmd.Stderr = os.Stderr
		_ = updateCmd.Run()
	}

	// Install Hyvä theme if requested
	if newHyva {
		if err := installHyvaComposer(wrapperPath, projectDir, hyvaRepoURL); err != nil {
			cli.PrintWarning("Hyvä installation failed: %v", err)
		}
	}

	// Success!
	fmt.Println()
	cli.PrintTitle("Installation Complete!")
	fmt.Println()
	cli.PrintSuccess("Project created successfully!")
	fmt.Println()

	dbPort := databaseHostPort(dbService, dbVersion)

	fmt.Println("Next steps:")
	fmt.Println()
	fmt.Println(cli.Bullet("1. Start services:"))
	fmt.Println("      cd " + cli.Highlight(projectDir))
	fmt.Println("      " + cli.Command("magebox start"))
	fmt.Println()
	fmt.Println(cli.Bullet("2. Install Magento:"))

	// Build setup:install command based on selected services
	// Sanitize database name (hyphens → underscores, matching ensureDatabase)
	dbName := strings.ReplaceAll(projectName, "-", "_")
	installCmd := fmt.Sprintf(`php bin/magento setup:install \
    --base-url=https://%s \
    --backend-frontname=admin \
    --db-host=127.0.0.1:%s \
    --db-name=%s \
    --db-user=root \
    --db-password=magebox`, domainInput, dbPort, dbName)

	// Add search engine config
	if searchEngine == "opensearch" {
		searchPort := docker.GetOpenSearchPort()
		installCmd += fmt.Sprintf(` \
    --search-engine=opensearch \
    --opensearch-host=127.0.0.1 \
    --opensearch-port=%d \
    --opensearch-index-prefix=%s \
    --opensearch-timeout=15`, searchPort, projectName)
	} else if searchEngine == "elasticsearch" {
		searchPort := docker.GetElasticsearchPort()
		installCmd += fmt.Sprintf(` \
    --search-engine=elasticsearch7 \
    --elasticsearch-host=127.0.0.1 \
    --elasticsearch-port=%d \
    --elasticsearch-index-prefix=%s \
    --elasticsearch-timeout=15`, searchPort, projectName)
	}

	// Add cache config (Valkey is Redis-compatible, same Magento flags)
	if enableRedis || enableValkey {
		installCmd += ` \
    --session-save=redis \
    --session-save-redis-host=127.0.0.1 \
    --session-save-redis-port=6379 \
    --session-save-redis-db=2 \
    --cache-backend=redis \
    --cache-backend-redis-server=127.0.0.1 \
    --cache-backend-redis-port=6379 \
    --cache-backend-redis-db=0 \
    --page-cache=redis \
    --page-cache-redis-server=127.0.0.1 \
    --page-cache-redis-port=6379 \
    --page-cache-redis-db=1`
	}

	// Add RabbitMQ config
	if enableRabbitMQ {
		installCmd += ` \
    --amqp-host=127.0.0.1 \
    --amqp-port=5672 \
    --amqp-user=guest \
    --amqp-password=guest`
	}

	fmt.Println("      " + cli.Command(installCmd))
	fmt.Println()

	if installSampleData {
		fmt.Println(cli.Bullet("3. Deploy sample data:"))
		fmt.Println("      " + cli.Command("php bin/magento sampledata:deploy"))
		fmt.Println("      " + cli.Command("php bin/magento setup:upgrade"))
		fmt.Println("      " + cli.Command("php bin/magento indexer:reindex"))
		fmt.Println("      " + cli.Command("php bin/magento cache:flush"))
		fmt.Println()
	}

	if newHyva {
		stepNum := "3"
		if installSampleData {
			stepNum = "4"
		}
		fmt.Println(cli.Bullet(stepNum + ". Activate Hyvä theme:"))
		fmt.Println("      Go to Admin > Content > Design > Configuration")
		fmt.Println("      Set the theme to " + cli.Highlight("Hyva/default"))
		fmt.Println()
	}

	fmt.Println("After setup, access your store at: " + cli.URL("https://"+domainInput))
	fmt.Println("Admin panel: " + cli.URL("https://"+domainInput+"/admin"))
	fmt.Println()

	return nil
}

// runNewQuick creates a new MageOS project with sensible defaults (no questions)
func runNewQuick(targetDir string, p *platform.Platform) error {
	if newHyva {
		cli.PrintTitle("Quick Install - MageOS with Sample Data + Hyvä Theme")
	} else {
		cli.PrintTitle("Quick Install - MageOS with Sample Data")
	}
	fmt.Println()

	// Load global config for TLD
	homeDir, _ := os.UserHomeDir()
	globalCfg, _ := config.LoadGlobalConfig(homeDir)
	tld := globalCfg.GetTLD()

	// Composer wrapper path (needed early for Hyvä auth check)
	wrapperPath := filepath.Join(p.MageBoxDir(), "bin", "composer")

	// Check Hyvä Composer repository URL if --hyva is set
	var hyvaRepoURL string
	if newHyva {
		var err error
		hyvaRepoURL, err = ensureHyvaRepoURL(wrapperPath)
		if err != nil {
			return err
		}
		if hyvaRepoURL == "" {
			return nil
		}
	}

	// Load versions from config
	versionsCfg, err := loadVersions(p)
	if err != nil {
		return fmt.Errorf("failed to load versions config: %w", err)
	}

	// Get default MageOS version
	mageosVersions := getMageOSVersions(versionsCfg)
	if len(mageosVersions) == 0 {
		return fmt.Errorf("no MageOS versions available")
	}

	// Defaults for quick mode - use config defaults
	selectedVersion := mageosVersions[0] // First version (should have default: true)
	for _, v := range mageosVersions {
		if v.Default {
			selectedVersion = v
			break
		}
	}
	selectedPHP := versionsCfg.Defaults.PHP
	dbVersion := versionsCfg.Defaults.MySQL
	searchVersion := versionsCfg.Defaults.OpenSearch

	// Determine project name and directory
	var projectName string
	var projectDir string

	// Normalize "./", ".", etc. to current directory
	cleanTarget := filepath.Clean(targetDir)
	if cleanTarget == "." {
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("failed to get current directory: %w", err)
		}
		projectDir = cwd
		projectName = config.ProjectNameFrom(filepath.Base(cwd))
	} else {
		projectDir, _ = filepath.Abs(cleanTarget)
		projectName = config.ProjectNameFrom(filepath.Base(cleanTarget))
	}

	// Domain from project name
	domainInput := projectName + "." + tld

	// Check PHP availability
	detector := php.NewDetector(p)
	installedVersions := detector.DetectInstalled()

	phpFound := false
	for _, v := range installedVersions {
		if v.Version == selectedPHP {
			phpFound = true
			break
		}
	}

	if !phpFound {
		// Try to find any compatible version
		for _, compatiblePHP := range selectedVersion.PHPVersions {
			for _, v := range installedVersions {
				if v.Version == compatiblePHP {
					selectedPHP = compatiblePHP
					phpFound = true
					cli.PrintWarning("PHP 8.3 not found, using PHP %s instead", selectedPHP)
					break
				}
			}
			if phpFound {
				break
			}
		}
	}

	if !phpFound {
		cli.PrintError("No compatible PHP version found!")
		fmt.Println()
		cli.PrintInfo("Install PHP 8.3 first:")
		fmt.Println("  macOS:  brew install php@8.3")
		fmt.Println("  Ubuntu: sudo apt install php8.3-fpm php8.3-cli ...")
		return nil
	}

	// Show what we're going to install
	fmt.Println("Configuration:")
	fmt.Println(cli.Bullet("Distribution: " + cli.Highlight("MageOS")))
	fmt.Println(cli.Bullet("Version:      " + cli.Highlight(selectedVersion.Name)))
	fmt.Println(cli.Bullet("PHP:          " + cli.Highlight(selectedPHP)))
	fmt.Println(cli.Bullet("Database:     " + cli.Highlight("MySQL "+dbVersion)))
	fmt.Println(cli.Bullet("Search:       " + cli.Highlight("OpenSearch "+searchVersion)))
	fmt.Println(cli.Bullet("Services:     " + cli.Highlight("Mailpit")))
	fmt.Println(cli.Bullet("Sample Data:  " + cli.Highlight("Yes")))
	if newHyva {
		fmt.Println(cli.Bullet("Hyvä Theme:   " + cli.Highlight("Yes")))
	}
	fmt.Println(cli.Bullet("Directory:    " + cli.Highlight(projectDir)))
	fmt.Println(cli.Bullet("Domain:       " + cli.Highlight(domainInput)))
	fmt.Println()

	// Create project directory and config first
	cli.PrintTitle("Installing %s", selectedVersion.Name)
	fmt.Println()

	// Get the correct PHP binary for this version
	phpBin := p.PHPBinary(selectedPHP)

	// Step 1: Create directory
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		return fmt.Errorf("failed to create project directory: %w", err)
	}

	// Step 2: Create .magebox.yaml first so our wrapper uses correct PHP
	cli.PrintInfo("Creating MageBox configuration...")

	mageboxConfig := fmt.Sprintf(`name: %s
domains:
  - host: %s
    root: pub
    ssl: true
php: "%s"
services:
  mysql: "%s"
  opensearch:
    version: "%s"
    memory: "2g"
  mailpit: true

commands:
  setup:
    description: "Run Magento setup"
    run: "php bin/magento setup:upgrade && php bin/magento cache:flush"
  reindex:
    description: "Reindex all indexes"
    run: "php bin/magento indexer:reindex"
  deploy:
    description: "Deploy static content"
    run: "php bin/magento setup:static-content:deploy -f"
  cache:
    description: "Flush all caches"
    run: "php bin/magento cache:flush"
`, projectName, domainInput, selectedPHP, dbVersion, searchVersion)

	mageboxFile := filepath.Join(projectDir, config.ConfigFileName)
	if err := os.WriteFile(mageboxFile, []byte(mageboxConfig), 0644); err != nil {
		cli.PrintWarning("Failed to create %s file: %v", config.ConfigFileName, err)
	} else {
		fmt.Printf("  Created %s\n", cli.Highlight(config.ConfigFileName))
	}

	// Step 3: Create composer.json and install MageOS
	fmt.Println()
	cli.PrintInfo("Installing MageOS via Composer...")
	fmt.Printf("  Using PHP %s: %s\n", selectedPHP, phpBin)

	// Create composer.json from proper template
	composerJSON, err := templates.GenerateMageOSComposerJSON(projectName, selectedVersion.Version)
	if err != nil {
		return fmt.Errorf("failed to generate composer.json: %w", err)
	}

	composerJSONFile := filepath.Join(projectDir, "composer.json")
	if err := os.WriteFile(composerJSONFile, composerJSON, 0644); err != nil {
		return fmt.Errorf("failed to create composer.json: %w", err)
	}

	// Run composer install using our wrapper
	compInstallCmd := exec.Command(wrapperPath, "install")
	compInstallCmd.Dir = projectDir
	compInstallCmd.Stdout = os.Stdout
	compInstallCmd.Stderr = os.Stderr
	compInstallCmd.Stdin = os.Stdin

	if err := compInstallCmd.Run(); err != nil {
		cli.PrintError("Composer install failed: %v", err)
		return err
	}

	// Install Hyvä theme if requested
	if newHyva {
		if err := installHyvaComposer(wrapperPath, projectDir, hyvaRepoURL); err != nil {
			cli.PrintError("Hyvä installation failed: %v", err)
			return err
		}
	}

	// Step 4: Start MageBox services
	fmt.Println()
	cli.PrintInfo("Starting MageBox services...")

	// Use project manager to start all services (nginx, php-fpm, docker)
	projectMgr := project.NewManager(p)
	startResult, err := projectMgr.Start(projectDir)
	if err != nil {
		cli.PrintWarning("Failed to start services: %v", err)
	} else {
		for _, svc := range startResult.Services {
			fmt.Printf("  %s %s\n", cli.Success("✓"), svc)
		}
		for _, warn := range startResult.Warnings {
			cli.PrintWarning("%s", warn)
		}
	}

	// Reload nginx to pick up new vhost
	nginxCtrl := nginx.NewController(p)
	if err := nginxCtrl.Reload(); err != nil {
		cli.PrintWarning("Failed to reload nginx: %v", err)
	}

	fmt.Println("  Services started " + cli.Success("✓"))

	// Wait for OpenSearch to be ready
	fmt.Println()
	cli.PrintInfo("Waiting for OpenSearch to be ready...")
	dbPort := databaseHostPort("mysql", dbVersion)
	opensearchPort := docker.GetOpenSearchPort()
	opensearchURL := fmt.Sprintf("http://127.0.0.1:%d", opensearchPort)
	for i := 0; i < OpenSearchReadinessMaxRetries; i++ {
		checkCmd := exec.Command("curl", "-s", "-o", "/dev/null", "-w", "%{http_code}", opensearchURL)
		output, err := checkCmd.Output()
		if err == nil && string(output) == "200" {
			fmt.Println("  OpenSearch ready " + cli.Success("✓"))
			break
		}
		if i == OpenSearchReadinessMaxRetries-1 {
			cli.PrintWarning("OpenSearch may not be ready, continuing anyway...")
		}
		time.Sleep(OpenSearchReadinessRetryInterval)
	}

	// Step 6: Run Magento setup:install
	fmt.Println()
	cli.PrintInfo("Running Magento setup:install (this may take several minutes)...")

	// Remove env.php before setup:install so Magento generates a clean one.
	// The Start() step may have created env.php (via ensureEnvPHP) with developer
	// mode and cache types enabled, which can interfere with DI preference resolution
	// during schema installation.
	envPHPPath := filepath.Join(projectDir, "app", "etc", "env.php")
	os.Remove(envPHPPath)

	// Sanitize database name (hyphens → underscores, matching ensureDatabase)
	dbName := strings.ReplaceAll(projectName, "-", "_")

	setupArgs := []string{
		"bin/magento", "setup:install",
		"--base-url=https://" + domainInput,
		"--backend-frontname=admin",
		"--db-host=127.0.0.1:" + dbPort,
		"--db-name=" + dbName,
		fmt.Sprintf("--db-user=%s", DefaultDBUser),
		fmt.Sprintf("--db-password=%s", DefaultDBPassword),
		"--admin-firstname=Admin",
		"--admin-lastname=User",
		fmt.Sprintf("--admin-email=%s", DefaultAdminEmail),
		fmt.Sprintf("--admin-user=%s", DefaultAdminUser),
		fmt.Sprintf("--admin-password=%s", DefaultAdminPassword),
		"--language=en_US",
		"--currency=USD",
		"--timezone=America/New_York",
		"--use-rewrites=1",
		"--search-engine=opensearch",
		"--opensearch-host=127.0.0.1",
		fmt.Sprintf("--opensearch-port=%d", opensearchPort),
		"--opensearch-index-prefix=" + projectName,
		"--opensearch-timeout=15",
	}

	phpWrapperPath := filepath.Join(p.MageBoxDir(), "bin", "php")
	setupCmd := exec.Command(phpWrapperPath, setupArgs...)
	setupCmd.Dir = projectDir
	setupCmd.Stdout = os.Stdout
	setupCmd.Stderr = os.Stderr
	setupCmd.Stdin = os.Stdin

	if err := setupCmd.Run(); err != nil {
		cli.PrintError("Magento setup:install failed: %v", err)
		fmt.Println()
		fmt.Println("You can retry manually with:")
		fmt.Println("  cd " + cli.Highlight(projectDir))
		fmt.Println("  " + cli.Command("php "+strings.Join(setupArgs, " ")))
		return err
	}

	fmt.Println("  Magento installed " + cli.Success("✓"))

	// Regenerate env.php with MageBox-specific settings (developer mode, Mailpit, etc.)
	// setup:install creates a basic env.php; we overwrite it with the full template.
	if err := projectMgr.RegenerateEnvPHP(projectDir); err != nil {
		cli.PrintWarning("Failed to regenerate env.php: %v", err)
	}

	// Step 7: Deploy sample data
	fmt.Println()
	cli.PrintInfo("Deploying sample data...")

	sampleDataCmd := exec.Command(phpWrapperPath, "bin/magento", "sampledata:deploy")
	sampleDataCmd.Dir = projectDir
	sampleDataCmd.Stdout = os.Stdout
	sampleDataCmd.Stderr = os.Stderr
	sampleDataCmd.Stdin = os.Stdin
	if err := sampleDataCmd.Run(); err != nil {
		cli.PrintWarning("sampledata:deploy failed: %v", err)
	}

	// Step 8: Run setup:upgrade
	fmt.Println()
	cli.PrintInfo("Running setup:upgrade...")

	upgradeCmd := exec.Command(phpWrapperPath, "bin/magento", "setup:upgrade")
	upgradeCmd.Dir = projectDir
	upgradeCmd.Stdout = os.Stdout
	upgradeCmd.Stderr = os.Stderr
	if err := upgradeCmd.Run(); err != nil {
		cli.PrintWarning("setup:upgrade failed: %v", err)
	}

	// Activate Hyvä theme after setup:upgrade has registered it in the database
	if newHyva {
		fmt.Println()
		activateHyvaTheme(phpWrapperPath, projectDir)
	}

	// Step 9: Reindex
	fmt.Println()
	cli.PrintInfo("Running indexer:reindex...")

	reindexCmd := exec.Command(phpWrapperPath, "bin/magento", "indexer:reindex")
	reindexCmd.Dir = projectDir
	reindexCmd.Stdout = os.Stdout
	reindexCmd.Stderr = os.Stderr
	if err := reindexCmd.Run(); err != nil {
		cli.PrintWarning("indexer:reindex failed: %v", err)
	}

	// Step 10: Flush cache
	fmt.Println()
	cli.PrintInfo("Flushing cache...")

	cacheCmd := exec.Command(phpWrapperPath, "bin/magento", "cache:flush")
	cacheCmd.Dir = projectDir
	cacheCmd.Stdout = os.Stdout
	cacheCmd.Stderr = os.Stderr
	if err := cacheCmd.Run(); err != nil {
		cli.PrintWarning("cache:flush failed: %v", err)
	}

	// Success!
	fmt.Println()
	cli.PrintTitle("Installation Complete!")
	fmt.Println()
	if newHyva {
		cli.PrintSuccess("MageOS project with Hyvä theme installed successfully!")
	} else {
		cli.PrintSuccess("MageOS project installed successfully!")
	}
	fmt.Println()
	fmt.Println("Your store is ready at: " + cli.URL("https://"+domainInput))
	fmt.Println("Admin panel: " + cli.URL("https://"+domainInput+"/admin"))
	fmt.Println()
	fmt.Println("Admin credentials:")
	fmt.Println("  Username: " + cli.Highlight(DefaultAdminUser))
	fmt.Println("  Password: " + cli.Highlight(DefaultAdminPassword))
	fmt.Println()

	return nil
}

// HyvaComposerRepoHost is the hostname for Hyvä's Private Packagist
const HyvaComposerRepoHost = "hyva-themes.repo.packagist.com"

// hasHyvaComposerAuth checks if Hyvä Composer authentication is already configured
func hasHyvaComposerAuth() bool {
	homeDir, _ := os.UserHomeDir()
	for _, authFile := range []string{
		filepath.Join(homeDir, ".config", "composer", "auth.json"),
		filepath.Join(homeDir, ".composer", "auth.json"),
	} {
		content, err := os.ReadFile(authFile)
		if err == nil && strings.Contains(string(content), HyvaComposerRepoHost) {
			return true
		}
	}
	return false
}

// getHyvaRepoURL checks the global Composer config for an existing Hyvä repository URL.
// Returns the URL if found, or empty string if not configured.
func getHyvaRepoURL() string {
	homeDir, _ := os.UserHomeDir()

	// Check global composer.json for existing Hyvä repo
	for _, globalComposer := range []string{
		filepath.Join(homeDir, ".config", "composer", "composer.json"),
		filepath.Join(homeDir, ".composer", "composer.json"),
	} {
		content, err := os.ReadFile(globalComposer)
		if err != nil {
			continue
		}
		if strings.Contains(string(content), HyvaComposerRepoHost) {
			// Extract the URL - look for the full repo URL pattern
			parts := strings.Split(string(content), "\"")
			for _, part := range parts {
				if strings.Contains(part, HyvaComposerRepoHost) && strings.HasPrefix(part, "https://") {
					return part
				}
			}
		}
	}

	return ""
}

// ensureHyvaRepoURL checks for an existing Hyvä repo URL and auth, or prompts the user.
// Returns the repo URL or empty string if the user declined.
func ensureHyvaRepoURL(composerWrapper string) (string, error) {
	repoURL := getHyvaRepoURL()
	hasAuth := hasHyvaComposerAuth()

	if repoURL != "" && hasAuth {
		fmt.Println("  " + cli.Success("✓") + " Found existing Hyvä Composer repository and authentication")
		return repoURL, nil
	}

	reader := bufio.NewReader(os.Stdin)

	// Prompt for repo URL if not found
	if repoURL == "" {
		fmt.Println()
		cli.PrintInfo("Hyvä theme requires a Private Packagist repository URL and token.")
		fmt.Println("  Find both in your Hyvä account at " + cli.URL("https://www.hyva.io/customer/account/login/"))
		fmt.Println()

		fmt.Print("  Hyvä Composer repository URL: ")
		input, _ := reader.ReadString('\n')
		repoURL = strings.TrimSpace(input)
		if repoURL == "" {
			cli.PrintError("Hyvä repository URL is required for Hyvä installation")
			return "", nil
		}

		if !strings.Contains(repoURL, HyvaComposerRepoHost) {
			cli.PrintError("Invalid URL: must be a %s URL", HyvaComposerRepoHost)
			return "", nil
		}

		// Ensure trailing slash
		if !strings.HasSuffix(repoURL, "/") {
			repoURL += "/"
		}
	} else {
		fmt.Println("  " + cli.Success("✓") + " Found existing Hyvä Composer repository")
	}

	// Prompt for auth token if not found
	if !hasAuth {
		fmt.Print("  Hyvä Composer token: ")
		input, _ := reader.ReadString('\n')
		token := strings.TrimSpace(input)
		if token == "" {
			cli.PrintError("Hyvä Composer token is required for Hyvä installation")
			return "", nil
		}

		// Configure http-basic auth: username is "token", password is the actual token
		authCmd := exec.Command(composerWrapper, "config", "--global",
			fmt.Sprintf("http-basic.%s", HyvaComposerRepoHost), "token", token)
		if err := authCmd.Run(); err != nil {
			return "", fmt.Errorf("failed to configure Hyvä Composer auth: %w", err)
		}
		fmt.Println("  " + cli.Success("✓") + " Hyvä Composer authentication configured")
	}

	return repoURL, nil
}

// installHyvaComposer adds the Hyvä repository and requires the theme package.
func installHyvaComposer(composerWrapper, projectDir, repoURL string) error {
	fmt.Println()
	cli.PrintInfo("Installing Hyvä theme via Composer...")

	// Add Hyvä repository to project composer.json
	repoCmd := exec.Command(composerWrapper, "config", "repositories.hyva-themes",
		"composer", repoURL)
	repoCmd.Dir = projectDir
	repoCmd.Stdout = os.Stdout
	repoCmd.Stderr = os.Stderr
	if err := repoCmd.Run(); err != nil {
		return fmt.Errorf("failed to add Hyvä Composer repository: %w", err)
	}

	// Require the Hyvä default theme
	requireCmd := exec.Command(composerWrapper, "require", "hyva-themes/magento2-default-theme")
	requireCmd.Dir = projectDir
	requireCmd.Stdout = os.Stdout
	requireCmd.Stderr = os.Stderr
	requireCmd.Stdin = os.Stdin
	if err := requireCmd.Run(); err != nil {
		return fmt.Errorf("hyvä theme composer require failed: %w", err)
	}

	fmt.Println("  Hyvä theme installed " + cli.Success("✓"))
	return nil
}

// HyvaDefaultThemeID is the theme_id for Hyva/default after setup:upgrade registers it.
const HyvaDefaultThemeID = "5"

// activateHyvaTheme sets the Hyvä theme as the active frontend theme.
func activateHyvaTheme(phpWrapper, projectDir string) {
	cli.PrintInfo("Activating Hyvä theme...")

	themeCmd := exec.Command(phpWrapper, "bin/magento", "config:set", "design/theme/theme_id", HyvaDefaultThemeID)
	themeCmd.Dir = projectDir
	themeCmd.Stdout = os.Stdout
	themeCmd.Stderr = os.Stderr
	if err := themeCmd.Run(); err != nil {
		cli.PrintWarning("Failed to activate Hyvä theme: %v", err)
		cli.PrintInfo("You can activate it manually: php bin/magento config:set design/theme/theme_id 5")
	} else {
		fmt.Println("  Hyvä theme activated " + cli.Success("✓"))
	}
}

// titleCase converts a string to title case (first letter uppercase)
// Used instead of deprecated strings.Title
func titleCase(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// databaseHostPort returns the host port of a database engine at version as a
// string, for setup:install. An invalid version gets the engine's default.
func databaseHostPort(engine, version string) string {
	inst, err := database.New(engine, version)
	if err != nil {
		inst, _ = database.New(engine, "")
	}
	return strconv.Itoa(inst.HostPort())
}
