package config

import "testing"

// rx's HTTP clients name themselves rx/<version>, the version
// `rx --version` prints; a build that carries none is "dev".
func TestUserAgent_NamesTheVersionRxPrints(t *testing.T) {
	cases := map[string]string{
		"v1.4.0":                  "rx/v1.4.0",
		"v1.4.0-3-gabc1234-dirty": "rx/v1.4.0-3-gabc1234-dirty",
		"dev":                     "rx/dev",
		"":                        "rx/dev",
	}
	for version, want := range cases {
		if got := UserAgent(version); got != want {
			t.Errorf("UserAgent(%q) = %q, want %q", version, got, want)
		}
	}
}
