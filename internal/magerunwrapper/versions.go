package magerunwrapper

import (
	"fmt"
	"strconv"
	"strings"
)

// magentoPackageNames lists the Composer package names used by Magento distributions.
var magentoPackageNames = []string{
	"magento/product-community-edition",
	"mage-os/mage-os-community-edition",
	"magento/magento2-community-edition",
}

const (
	// legacyVersion is the last n98-magerun2 release compatible with Magento < 2.4.5.
	legacyVersion = "7.5.0"
	// legacyMinorCutoff is the first 2.4.x minor that works with the modern magerun2 series.
	legacyMinorCutoff = 5
)

// needsLegacy reports whether magentoVersion requires the 7.x magerun2 series.
// Returns false (use latest) when version is empty or not a 2.4.x string.
func needsLegacy(magentoVersion string) bool {
	minor, ok := parseMagentoMinor(magentoVersion)
	return ok && minor < legacyMinorCutoff
}

// parseMagentoMinor extracts the patch number from a 2.4.x version string such
// as "2.4.8" or "2.4.5-p1". Returns (0, false) for any non-2.4.x input.
func parseMagentoMinor(version string) (int, bool) {
	version = strings.TrimPrefix(version, "v")
	if idx := strings.IndexByte(version, '-'); idx >= 0 {
		version = version[:idx]
	}
	parts := strings.SplitN(version, ".", 3)
	if len(parts) != 3 || parts[0] != "2" || parts[1] != "4" {
		return 0, false
	}
	minor, err := strconv.Atoi(parts[2])
	if err != nil {
		return 0, false
	}
	return minor, true
}

// normalizePHP reduces a PHP version such as "8.5", "8.5.1" or "8.5.0-dev" to
// its minor version ("8.5"). Returns "" when version is not recognizable.
func normalizePHP(version string) string {
	version = strings.TrimSpace(strings.Trim(strings.TrimSpace(version), `"'`))
	parts := strings.SplitN(version, ".", 3)
	if len(parts) < 2 {
		return ""
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return ""
	}
	minorDigits := parts[1]
	for i, r := range minorDigits {
		if r < '0' || r > '9' {
			minorDigits = minorDigits[:i]
			break
		}
	}
	minor, err := strconv.Atoi(minorDigits)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d.%d", major, minor)
}

// parseMinPHP returns the lowest PHP minor version allowed by a Composer
// constraint such as "^8.2", "^7.4||^8.0" or ">=8.1 <8.5". Returns "" when no
// lower bound can be determined (treated as "no requirement").
func parseMinPHP(constraint string) string {
	var lowest string
	for _, alt := range strings.Split(strings.ReplaceAll(constraint, "||", "|"), "|") {
		fields := strings.Fields(strings.ReplaceAll(alt, ",", " "))
		if len(fields) == 0 {
			continue
		}
		first := fields[0]
		if strings.HasPrefix(first, "<") || strings.HasPrefix(first, "!=") {
			continue // only an upper bound: no usable minimum
		}
		v := normalizePHP(strings.TrimLeft(first, "^~>=v"))
		if v == "" {
			if major, err := strconv.Atoi(strings.TrimLeft(first, "^~>=v")); err == nil {
				v = fmt.Sprintf("%d.0", major)
			} else {
				continue
			}
		}
		if lowest == "" || compareVersions(v, lowest) < 0 {
			lowest = v
		}
	}
	return lowest
}

// phpSatisfies reports whether phpVersion meets minPHP. An unknown PHP version
// or an unknown minimum is treated as compatible.
func phpSatisfies(phpVersion, minPHP string) bool {
	if phpVersion == "" || minPHP == "" {
		return true
	}
	return compareVersions(phpVersion, minPHP) >= 0
}

// compareVersions returns >0 if a is newer than b, 0 if equal, <0 if older.
func compareVersions(a, b string) int {
	ap := strings.SplitN(a, ".", 3)
	bp := strings.SplitN(b, ".", 3)
	for i := range 3 {
		x := versionPart(ap, i)
		y := versionPart(bp, i)
		if x != y {
			return x - y
		}
	}
	return 0
}

func versionPart(parts []string, i int) int {
	if i >= len(parts) {
		return 0
	}
	n, _ := strconv.Atoi(parts[i])
	return n
}
