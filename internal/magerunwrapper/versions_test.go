package magerunwrapper

import "testing"

func TestParseMagentoMinor(t *testing.T) {
	tests := []struct {
		version string
		minor   int
		ok      bool
	}{
		{"2.4.0", 0, true},
		{"2.4.4", 4, true},
		{"2.4.5", 5, true},
		{"2.4.8", 8, true},
		{"2.4.5-p1", 5, true},
		{"2.4.8-p3", 8, true},
		{"v2.4.7", 7, true},
		// non-2.4.x inputs
		{"2.3.7", 0, false},
		{"3.0.0", 0, false},
		{"103.0.8", 0, false}, // magento/framework version
		{"", 0, false},
		{"invalid", 0, false},
	}

	for _, tt := range tests {
		got, ok := parseMagentoMinor(tt.version)
		if ok != tt.ok || got != tt.minor {
			t.Errorf("parseMagentoMinor(%q) = (%d, %v), want (%d, %v)", tt.version, got, ok, tt.minor, tt.ok)
		}
	}
}

func TestNeedsLegacy(t *testing.T) {
	tests := []struct {
		version string
		legacy  bool
	}{
		{"2.4.0", true},
		{"2.4.3", true},
		{"2.4.4", true},
		{"2.4.5", false},
		{"2.4.8", false},
		{"2.4.4-p1", true},
		{"2.4.5-p2", false},
		// unknown/empty — fall back to latest
		{"", false},
		{"invalid", false},
		{"2.3.7", false},
	}

	for _, tt := range tests {
		got := needsLegacy(tt.version)
		if got != tt.legacy {
			t.Errorf("needsLegacy(%q) = %v, want %v", tt.version, got, tt.legacy)
		}
	}
}

func TestNormalizePHP(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"8.5", "8.5"},
		{"8.5.1", "8.5"},
		{"8.4.0-dev", "8.4"},
		{`"8.3"`, "8.3"},
		{" 8.2 ", "8.2"},
		{"8.10", "8.10"},
		{"8", ""},
		{"", ""},
		{"latest", ""},
	}
	for _, tt := range tests {
		if got := normalizePHP(tt.in); got != tt.want {
			t.Errorf("normalizePHP(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestParseMinPHP(t *testing.T) {
	tests := []struct {
		constraint, want string
	}{
		{"^8.2", "8.2"},
		{"^8.0", "8.0"},
		{"^7.4||^8.0", "7.4"},
		{"^8.1 || ^7.4", "7.4"},
		{"^7.4|^8.0", "7.4"},
		{">=8.1", "8.1"},
		{">=8.1 <8.5", "8.1"},
		{">=8.1,<8.5", "8.1"},
		{"~8.3.0", "8.3"},
		{"^8", "8.0"},
		{"<9.0", ""},
		{"*", ""},
		{"", ""},
	}
	for _, tt := range tests {
		if got := parseMinPHP(tt.constraint); got != tt.want {
			t.Errorf("parseMinPHP(%q) = %q, want %q", tt.constraint, got, tt.want)
		}
	}
}

func TestPHPSatisfies(t *testing.T) {
	tests := []struct {
		php, min string
		want     bool
	}{
		{"8.5", "8.2", true},
		{"8.2", "8.2", true},
		{"8.1", "8.2", false},
		{"8.10", "8.2", true},
		{"7.4", "8.0", false},
		{"", "8.2", true},
		{"8.1", "", true},
	}
	for _, tt := range tests {
		if got := phpSatisfies(tt.php, tt.min); got != tt.want {
			t.Errorf("phpSatisfies(%q, %q) = %v, want %v", tt.php, tt.min, got, tt.want)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int // sign only
	}{
		{"10.1.0", "9.5.1", 1},
		{"9.5.1", "10.0.0", -1},
		{"9.4.0", "9.4.0", 0},
		{"8.10", "8.9", 1},
	}
	for _, tt := range tests {
		got := compareVersions(tt.a, tt.b)
		if (got > 0) != (tt.want > 0) || (got < 0) != (tt.want < 0) {
			t.Errorf("compareVersions(%q, %q) = %d, want sign %d", tt.a, tt.b, got, tt.want)
		}
	}
}
