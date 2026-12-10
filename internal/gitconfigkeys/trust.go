package gitconfigkeys

import "strings"

// transportTrustHTTPKeys are the variables of an http or http.<url> section that decide where a
// git network call sends the user's login and whether it checks who answers (ADR 0113 decision
// 8): a proxy, the TLS trust and client-identity files, an extra header, a forced DNS answer and
// a cookie file. sslverify belongs here only when false; [IsTransportTrustKey] reads its value.
var transportTrustHTTPKeys = map[string]bool{
	"proxy":          true,
	"sslverify":      true,
	"sslcainfo":      true,
	"sslcapath":      true,
	"sslcert":        true,
	"sslkey":         true,
	"extraheader":    true,
	"curloptresolve": true,
	"cookiefile":     true,
}

// transportTrustURLSuffixes are the url.<base> variables that rewrite a remote URL to base, so a
// fetch or push meant for one host reaches another.
var transportTrustURLSuffixes = []string{".insteadof", ".pushinsteadof"}

// IsTransportTrustKey reports whether the config key, set to value, is a transport-trust key of
// ADR 0113 decision 8: an http.<var> or http.<url>.<var> key whose variable is one of
// proxy, sslVerify, sslCAInfo, sslCAPath, sslCert, sslKey, extraHeader, curloptResolve and
// cookieFile — sslVerify only when git reads it as false — or a url.<base>.insteadOf or
// url.<base>.pushInsteadOf rewrite. hasValue is false for a bare key (`[http] sslVerify` with no
// `=`), which git reads as true.
//
// key is in git's listing form: section and variable lowercase, the <url> or <base> subsection
// as written. The variable is the part after the LAST dot, because a subsection URL holds dots of
// its own.
func IsTransportTrustKey(key, value string, hasValue bool) bool {
	key = strings.ToLower(key)
	if rest, ok := strings.CutPrefix(key, "url."); ok {
		for _, suffix := range transportTrustURLSuffixes {
			if strings.HasSuffix(rest, suffix) {
				return true
			}
		}
		return false
	}
	rest, ok := strings.CutPrefix(key, "http.")
	if !ok {
		return false
	}
	variable := rest[strings.LastIndex(rest, ".")+1:]
	if !transportTrustHTTPKeys[variable] {
		return false
	}
	if variable == "sslverify" {
		return hasValue && gitReadsFalse(value)
	}
	return true
}

// gitFalseWords are the words git reads as a false boolean, compared case-insensitively.
var gitFalseWords = map[string]bool{"false": true, "no": true, "off": true}

// gitReadsFalse reports whether git reads value, given with `=`, as a false boolean
// (git_parse_maybe_bool): an empty value, false/no/off in any case, or an integer git parses as
// zero. A value git cannot read as a boolean at all is not false — git refuses it and dies.
func gitReadsFalse(value string) bool {
	return value == "" || gitFalseWords[strings.ToLower(value)] || gitIntegerIsZero(value)
}

// gitIntegerIsZero reports whether git's integer parse (strtoimax with base 0, then an optional
// k, m or g unit in any case) accepts value and reads it as zero: `0`, `00`, `0x0`, `-0`, `0k`.
// Leading white space and a sign are skipped as strtoimax skips them; a value with no digits, a
// digit outside its base or any other trailing text is no integer to git.
func gitIntegerIsZero(value string) bool {
	rest := strings.TrimLeft(value, " \t\n\v\f\r")
	if rest != "" && (rest[0] == '+' || rest[0] == '-') {
		rest = rest[1:]
	}
	digits, base := rest, "0123456789"
	switch {
	case len(rest) > 2 && (rest[:2] == "0x" || rest[:2] == "0X") && isHexDigit(rest[2]):
		digits, base = rest[2:], "0123456789abcdefABCDEF"
	case strings.HasPrefix(rest, "0"):
		base = "01234567"
	}
	end := 0
	for end < len(digits) && strings.IndexByte(base, digits[end]) >= 0 {
		end++
	}
	if end == 0 {
		return false
	}
	switch strings.ToLower(digits[end:]) {
	case "", "k", "m", "g":
		return strings.Trim(digits[:end], "0") == ""
	}
	return false
}

// isHexDigit reports whether c is a hexadecimal digit in either case.
func isHexDigit(c byte) bool {
	return ('0' <= c && c <= '9') || ('a' <= c && c <= 'f') || ('A' <= c && c <= 'F')
}
