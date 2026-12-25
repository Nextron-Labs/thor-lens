package config

import "testing"

func TestValidateBaseURLHTTPHosts(t *testing.T) {
	for _, test := range []struct {
		url string
		ok  bool
	}{
		{"", true},
		{"https://gateway.example/v1", true},
		// This machine.
		{"http://localhost:8000/v1", true},
		{"http://127.0.0.1:8000", true},
		{"http://[::1]:8000", true},
		// A private network.
		{"http://192.168.1.10:8000/v1", true},
		{"http://10.0.0.5", true},
		{"http://172.16.4.4:1234", true},
		{"http://[fd00::10]:8000", true},
		{"http://mac-studio.local:8000/v1", true},
		{"http://Mac-Studio.LOCAL.:8000/v1", true},
		{"http://llm.home.arpa", true},
		{"http://host.docker.internal:8000/v1", true},
		{"http://host.containers.internal:8000/v1", true},
		{"http://ollama:11434", true},
		// Anything else needs https.
		{"http://gateway.example/v1", false},
		{"http://8.8.8.8/v1", false},
		{"http://172.32.0.1", false},
		{"http://100.64.0.1", false},
		{"http://localhost.gateway.example", false},
		{"http://local", true},
		{"http://notlocal.example.local.example", false},
		// Cloud credentials, and numbers the resolver reads as an address.
		{"http://169.254.169.254/latest", false},
		{"http://[fe80::1]:8000", false},
		{"http://metadata/v1", false},
		{"http://metadata.google.internal/v1", false},
		{"http://instance-data.ec2.internal", false},
		{"http://instance-data", false},
		{"http://134744072", false},
		{"http://0x08080808", false},
		{"http://user@192.168.1.10:8000", false},
		{"localhost:8000/v1", false},
	} {
		if err := ValidateBaseURL(test.url); (err == nil) != test.ok {
			t.Errorf("ValidateBaseURL(%q) = %v, want accepted %v", test.url, err, test.ok)
		}
	}
}
