package provider

import "testing"

func TestIsLocalEndpoint(t *testing.T) {
	t.Parallel()
	tests := []struct {
		endpoint string
		want     bool
	}{
		{"http://127.0.0.1:8080", true},
		{"http://localhost:1111/v1", true},
		{"http://LOCALHOST", true},
		{"http://api.localhost", true},
		{"http://[::1]:8080", true},
		{"http://0.0.0.0:8080", true},
		{"http://10.0.0.5", true},
		{"http://172.16.0.1", true},
		{"http://192.168.1.20:8080", true},
		{"http://169.254.10.1", true},
		{"http://[fd00::1]:8080", true},
		{"http://[fe80::1%25eth0]:8080", true},
		{"http://[::ffff:192.168.1.20]:8080", true},
		{"http://[::ffff:100.99.221.75]", true},
		{"http://100.64.0.0", true},
		{"http://100.99.221.75:1111", true},
		{"http://100.127.255.255", true},
		{"https://user:pw@192.168.1.20/api", true},
		{"http://apollo:1111", true},
		{"https://mylocal", true},
		{"http://apollo.local:1111", true},
		{"http://apollo.local.:1111", true},
		{"http://apollo.lan", true},
		{"http://gpu.home.arpa", true},
		{"http://gpu.corp.internal", true},
		{"https://apollo.tail1234.ts.net", true},
		{" http://127.0.0.1:8080 ", true},

		{"https://openrouter.ai/api", false},
		{"https://api.anthropic.com", false},
		{"https://api.openai.com/v1?via=localhost", false},
		{"https://localhost.example.com", false},
		{"https://127.0.0.1.example.com", false},
		{"https://thelocal.example", false},
		{"http://100.63.255.255", false},
		{"http://100.128.0.0", false},
		{"http://172.32.0.1", false},
		{"http://8.8.8.8", false},
		{"http://[2606:4700::1111]", false},
		{"http://[::ffff:8.8.8.8]", false},
		{"localhost:1111", false},
		{"", false},
		{"http://", false},
		{"http://[::1", false},
	}
	for _, tt := range tests {
		if got := IsLocalEndpoint(tt.endpoint); got != tt.want {
			t.Errorf("IsLocalEndpoint(%q) = %v, want %v", tt.endpoint, got, tt.want)
		}
	}
}
