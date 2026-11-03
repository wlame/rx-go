package webapi

import "testing"

// The `rx serve` defaults are part of the wire contract. A user who swaps
// this backend for another must not have to change the URL they were
// using. The host's default is applied here; the port's, 7777, is the
// default of the --port flag (internal/clicommand), because a port of 0
// asks the system for a free one.
func TestApplyConfigDefaults_BindHostIsTheLoopbackAndPortZeroStays(t *testing.T) {
	var cfg Config
	applyConfigDefaults(&cfg)

	if cfg.Host != "127.0.0.1" {
		t.Errorf("default host = %q, want 127.0.0.1", cfg.Host)
	}
	if cfg.Port != 0 {
		t.Errorf("port = %d, want 0 (the system's choice)", cfg.Port)
	}
}

// An explicit value must survive the defaulting pass — the defaults fill
// gaps, they do not override.
func TestApplyConfigDefaults_KeepsAnExplicitBindAddress(t *testing.T) {
	cfg := Config{Host: "0.0.0.0", Port: 8080}
	applyConfigDefaults(&cfg)

	if cfg.Host != "0.0.0.0" || cfg.Port != 8080 {
		t.Errorf("got %s:%d, want 0.0.0.0:8080", cfg.Host, cfg.Port)
	}
}
