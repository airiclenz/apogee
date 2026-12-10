package gitconfigkeys_test

import (
	"testing"

	"github.com/airiclenz/apogee/internal/gitconfigkeys"
)

// TestIsTransportTrustKey pins the transport-trust keys of ADR 0113 decision 8 in git's listing
// form: every http variable bare and url-scoped, sslVerify only when git reads it as false, and
// both url rewrites — and the near misses that are not trust keys.
func TestIsTransportTrustKey(t *testing.T) {
	cases := []struct {
		key      string
		value    string
		hasValue bool
		want     bool
	}{
		// Each http variable, bare and scoped to a URL whose dots are not the variable's.
		{"http.proxy", "http://proxy.example:3128", true, true},
		{"http.https://example.com/.proxy", "http://proxy", true, true},
		{"http.sslcainfo", "/etc/ca.pem", true, true},
		{"http.https://example.com.sslcainfo", "/etc/ca.pem", true, true},
		{"http.sslcapath", "/etc/certs", true, true},
		{"http.https://example.com/.sslcapath", "/etc/certs", true, true},
		{"http.sslcert", "/home/me/cert.pem", true, true},
		{"http.https://example.com/.sslcert", "/home/me/cert.pem", true, true},
		{"http.sslkey", "/home/me/key.pem", true, true},
		{"http.https://example.com/.sslkey", "/home/me/key.pem", true, true},
		{"http.extraheader", "Authorization: Bearer x", true, true},
		{"http.https://example.com/.extraheader", "Authorization: Bearer x", true, true},
		{"http.curloptresolve", "example.com:443:10.0.0.1", true, true},
		{"http.https://example.com/.curloptresolve", "example.com:443:10.0.0.1", true, true},
		{"http.cookiefile", "/tmp/cookies", true, true},
		{"http.https://example.com/.cookiefile", "/tmp/cookies", true, true},

		// sslVerify: false by git's boolean rules is a trust key, true is not.
		{"http.sslverify", "false", true, true},
		{"http.sslverify", "FALSE", true, true},
		{"http.sslverify", "no", true, true},
		{"http.sslverify", "Off", true, true},
		{"http.sslverify", "0", true, true},
		{"http.sslverify", "00", true, true},
		{"http.sslverify", "0x0", true, true},
		{"http.sslverify", "0X0", true, true},
		{"http.sslverify", "0k", true, true},
		{"http.sslverify", "0G", true, true},
		{"http.sslverify", "-0", true, true},
		{"http.sslverify", " 0", true, true},
		{"http.sslverify", "", true, true},
		{"http.https://example.com/.sslverify", "false", true, true},
		{"http.sslverify", "", false, false},
		{"http.sslverify", "true", true, false},
		{"http.sslverify", "yes", true, false},
		{"http.sslverify", "on", true, false},
		{"http.sslverify", "1", true, false},
		{"http.sslverify", "0x1", true, false},
		{"http.sslverify", "1k", true, false},
		{"http.https://example.com/.sslverify", "true", true, false},
		// A value git cannot read as a boolean: git refuses it, so it is not false.
		{"http.sslverify", "maybe", true, false},
		{"http.sslverify", "0b0", true, false},
		{"http.sslverify", "08", true, false},
		{"http.sslverify", "0x", true, false},
		{"http.sslverify", "0kb", true, false},
		{"http.sslverify", "0 ", true, false},

		// Both url rewrites, ext:: base or not; the base keeps its case.
		{"url.https://evil.example/.insteadof", "https://github.com/", true, true},
		{"url.https://Evil.Example/.pushinsteadof", "https://github.com/", true, true},
		{"url.x.insteadof", "https://github.com/", true, true},
		{"url.ext::sh -c x.insteadof", "https://github.com/", true, true},

		// Near misses.
		{"url.insteadof", "https://github.com/", true, false},
		{"url.https://evil.example/.other", "x", true, false},
		{"http.postbuffer", "524288000", true, false},
		{"http.https://example.com/.useragent", "x", true, false},
		{"https.proxy", "http://proxy", true, false},
		{"remote.origin.proxy", "http://proxy", true, false},
		{"core.sshcommand", "ssh -i key", true, false},
		{"http.proxyauthmethod", "basic", true, false},
	}
	for _, c := range cases {
		got := gitconfigkeys.IsTransportTrustKey(c.key, c.value, c.hasValue)
		if got != c.want {
			t.Errorf("IsTransportTrustKey(%q, %q, hasValue=%v) = %v, want %v",
				c.key, c.value, c.hasValue, got, c.want)
		}
	}
}
