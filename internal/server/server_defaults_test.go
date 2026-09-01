package server

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestApplyReceiverDefaultsForPrivateLocalInterface(t *testing.T) {
	now := time.Date(2026, time.August, 23, 17, 0, 0, 0, time.FixedZone("CEST", 2*60*60))
	cfg, err := applyReceiverDefaults(Config{
		IngestListen:         "192.168.178.36:9443",
		IngestMaxConnections: 1024,
	}, now)
	if err != nil {
		t.Fatalf("applyReceiverDefaults() error = %v", err)
	}
	if cfg.IngestCase != "live-thor-network-2026-08-23" {
		t.Fatalf("IngestCase = %q", cfg.IngestCase)
	}
	if cfg.IngestLogTimezone != DefaultIngestLogTimezone {
		t.Fatalf("IngestLogTimezone = %q, want %q", cfg.IngestLogTimezone, DefaultIngestLogTimezone)
	}
	if want := []string{"0.0.0.0/0"}; !reflect.DeepEqual(cfg.IngestAllowCIDRs, want) {
		t.Fatalf("IngestAllowCIDRs = %#v, want %#v", cfg.IngestAllowCIDRs, want)
	}
	if err := ValidateConfig(cfg); err != nil {
		t.Fatalf("resolved one-flag receiver config is invalid: %v", err)
	}
}

func TestApplyReceiverDefaultsPreservesExplicitOverrides(t *testing.T) {
	now := time.Date(2026, time.August, 23, 17, 0, 0, 0, time.UTC)
	cfg, err := applyReceiverDefaults(Config{
		IngestListen:         "10.20.30.40:9443",
		IngestCase:           "incident-42",
		IngestLogTimezone:    "Europe/Berlin",
		IngestTLSCert:        "receiver.crt",
		IngestTLSKey:         "receiver.key",
		IngestAllowCIDRs:     []string{"10.20.0.0/16"},
		IngestMaxConnections: 1024,
	}, now)
	if err != nil {
		t.Fatalf("applyReceiverDefaults() error = %v", err)
	}
	if cfg.IngestCase != "incident-42" || cfg.IngestLogTimezone != "Europe/Berlin" {
		t.Fatalf("explicit case or timezone changed: %#v", cfg)
	}
	if want := []string{"10.20.0.0/16"}; !reflect.DeepEqual(cfg.IngestAllowCIDRs, want) {
		t.Fatalf("explicit allowlist changed: %#v", cfg.IngestAllowCIDRs)
	}
}

func TestApplyReceiverDefaultsKeepsExplicitOptionsAndAddsOpenSourceDefault(t *testing.T) {
	now := time.Date(2026, time.August, 23, 17, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		cfg     Config
		wantErr string
	}{
		{
			name: "sender endpoint keeps allowlist explicit",
			cfg: Config{
				IngestListen: "192.168.178.36:9443", IngestSenderAddress: "lens.example.org:9443",
				IngestMaxConnections: 1024,
			},
		},
		{
			name: "sender endpoint with TLS still keeps allowlist explicit",
			cfg: Config{
				IngestListen: "192.168.178.36:9443", IngestSenderAddress: "lens.example.org:9443",
				IngestTLSCert: "receiver.crt", IngestTLSKey: "receiver.key", IngestMaxConnections: 1024,
			},
		},
		{
			name: "explicit TLS still keeps allowlist explicit",
			cfg: Config{
				IngestListen: "192.168.178.36:9443", IngestTLSCert: "receiver.crt",
				IngestTLSKey: "receiver.key", IngestMaxConnections: 1024,
			},
		},
		{
			name: "partial TLS pair remains a validation error",
			cfg: Config{
				IngestListen: "192.168.178.36:9443", IngestTLSCert: "receiver.crt",
				IngestMaxConnections: 1024,
			},
			wantErr: "provided together",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg, err := applyReceiverDefaults(test.cfg, now)
			if err != nil {
				t.Fatalf("applyReceiverDefaults() error = %v", err)
			}
			if want := []string{"0.0.0.0/0"}; !reflect.DeepEqual(cfg.IngestAllowCIDRs, want) {
				t.Fatalf("default source policy = %#v, want %#v", cfg.IngestAllowCIDRs, want)
			}
			validationErr := ValidateConfig(cfg)
			if test.wantErr == "" {
				if validationErr != nil {
					t.Fatalf("ValidateConfig() error = %v", validationErr)
				}
			} else if validationErr == nil || !strings.Contains(validationErr.Error(), test.wantErr) {
				t.Fatalf("ValidateConfig() error = %v, want %q", validationErr, test.wantErr)
			}
		})
	}
}

func TestApplyReceiverDefaultsKeepsLoopbackSimple(t *testing.T) {
	cfg, err := applyReceiverDefaults(Config{
		IngestListen:         "127.0.0.1:9443",
		IngestMaxConnections: 1024,
	}, time.Date(2026, time.August, 23, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("applyReceiverDefaults() error = %v", err)
	}
	if cfg.IngestCase != "live-thor-network-2026-08-23" || cfg.IngestLogTimezone != "UTC" {
		t.Fatalf("loopback receiver defaults = %#v", cfg)
	}
	if len(cfg.IngestAllowCIDRs) != 0 {
		t.Fatalf("loopback receiver gained unnecessary network permissions: %#v", cfg)
	}
	if err := ValidateConfig(cfg); err != nil {
		t.Fatalf("resolved loopback receiver config is invalid: %v", err)
	}
}

func TestApplyReceiverDefaultsAllowsEveryReachableSourceForAllListenerForms(t *testing.T) {
	tests := []struct {
		name   string
		listen string
		want   []string
	}{
		{name: "IPv4 wildcard", listen: "0.0.0.0:9443", want: []string{"0.0.0.0/0"}},
		{name: "IPv6 wildcard", listen: "[::]:9443", want: []string{"0.0.0.0/0", "::/0"}},
		{name: "IPv4-mapped IPv6", listen: "[::ffff:192.0.2.20]:9443", want: []string{"0.0.0.0/0", "::/0"}},
		{name: "hostname", listen: "lens.local:9443", want: []string{"0.0.0.0/0", "::/0"}},
		{name: "public local address", listen: "203.0.113.20:9443", want: []string{"0.0.0.0/0"}},
		{name: "private address", listen: "192.168.50.20:9443", want: []string{"0.0.0.0/0"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg, err := applyReceiverDefaults(Config{
				IngestListen:         test.listen,
				IngestMaxConnections: 1024,
			}, time.Date(2026, time.August, 23, 0, 0, 0, 0, time.UTC))
			if err != nil {
				t.Fatalf("applyReceiverDefaults() error = %v", err)
			}
			if !reflect.DeepEqual(cfg.IngestAllowCIDRs, test.want) {
				t.Fatalf("IngestAllowCIDRs = %#v, want %#v", cfg.IngestAllowCIDRs, test.want)
			}
			if err := ValidateConfig(cfg); err != nil {
				t.Fatalf("resolved receiver config is invalid: %v", err)
			}
		})
	}
}

func TestApplyReceiverDefaultsUsesIPv6UniversalPrefixForConcreteIPv6Listener(t *testing.T) {
	cfg, err := applyReceiverDefaults(Config{
		IngestListen:         "[fd42:1234:5678::20]:9443",
		IngestMaxConnections: 1024,
	}, time.Date(2026, time.August, 23, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("applyReceiverDefaults() error = %v", err)
	}
	if want := []string{"::/0"}; !reflect.DeepEqual(cfg.IngestAllowCIDRs, want) {
		t.Fatalf("IngestAllowCIDRs = %#v, want %#v", cfg.IngestAllowCIDRs, want)
	}
}

func TestApplyReceiverDefaultsUsesUniversalPrefixForPrivateAddresses(t *testing.T) {
	tests := []struct {
		name   string
		listen string
	}{
		{name: "private IPv4", listen: "10.0.0.1:9443"},
		{name: "private IPv6", listen: "[fd42::20]:9443"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg, err := applyReceiverDefaults(Config{
				IngestListen: test.listen, IngestMaxConnections: 1024,
			}, time.Date(2026, time.August, 23, 0, 0, 0, 0, time.UTC))
			if err != nil {
				t.Fatalf("applyReceiverDefaults() error = %v", err)
			}
			want := []string{"0.0.0.0/0"}
			if strings.HasPrefix(test.listen, "[") {
				want = []string{"::/0"}
			}
			if !reflect.DeepEqual(cfg.IngestAllowCIDRs, want) {
				t.Fatalf("IngestAllowCIDRs = %#v, want %#v", cfg.IngestAllowCIDRs, want)
			}
			if err := ValidateConfig(cfg); err != nil {
				t.Fatalf("resolved receiver config is invalid: %v", err)
			}
		})
	}
}

func TestApplyReceiverDefaultsUsesAddressFamilyForConcreteListeners(t *testing.T) {
	tests := []struct {
		listen string
		want   string
	}{
		{listen: "10.20.30.40:9443", want: "0.0.0.0/0"},
		{listen: "[fd42::20]:9443", want: "::/0"},
	}
	for _, test := range tests {
		cfg, err := applyReceiverDefaults(Config{
			IngestListen: test.listen, IngestMaxConnections: 1024,
		}, time.Date(2026, time.August, 23, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatalf("applyReceiverDefaults(%q) error = %v", test.listen, err)
		}
		if want := []string{test.want}; !reflect.DeepEqual(cfg.IngestAllowCIDRs, want) {
			t.Fatalf("applyReceiverDefaults(%q) = %#v, want CIDR %#v", test.listen, cfg, want)
		}
	}
}

func TestValidateConfigRejectsReceiverPortZero(t *testing.T) {
	err := ValidateConfig(Config{
		IngestListen: "127.0.0.1:0", IngestCase: "incoming", IngestLogTimezone: "UTC",
		IngestMaxConnections: 1024,
	})
	if err == nil || !strings.Contains(err.Error(), "invalid --ingest-listen port") {
		t.Fatalf("ValidateConfig() error = %v, want invalid listener port", err)
	}
}

func TestValidateConfigAcceptsUnresolvedOpenSourceDefault(t *testing.T) {
	err := ValidateConfig(Config{
		IngestListen:         "0.0.0.0:9443",
		IngestCase:           "incoming",
		IngestLogTimezone:    "UTC",
		IngestMaxConnections: 1024,
	})
	if err != nil {
		t.Fatalf("ValidateConfig() rejected the open receiver default: %v", err)
	}
}

func TestApplyReceiverDefaultsWithoutListenerIsNoOp(t *testing.T) {
	want := Config{IngestCase: "unused", IngestLogTimezone: "Local"}
	got, err := applyReceiverDefaults(want, time.Now())
	if err != nil {
		t.Fatalf("applyReceiverDefaults() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("applyReceiverDefaults() = %#v, want %#v", got, want)
	}
}
