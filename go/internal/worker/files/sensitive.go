package files

import (
	"path"
	"strings"
)

// sensitivePatterns are the file names that often hold passwords or keys
// (spec §4.4), as path.Match patterns in lower case. A listing marks a file
// with such a name sensitive, and reading one needs allow_sensitive, which
// the browser sends once the owner has confirmed.
//
// This guards against showing a secret by accident, for example while
// sharing a screen. It is not protection: the agent and the terminal can
// read the same files.
var sensitivePatterns = []string{
	".env", ".env.*",
	"*.pem", "*.key", "*.p12", "*.pfx",
	"id_rsa*", "id_ecdsa*", "id_ed25519*",
	".netrc", ".npmrc", ".pypirc", ".git-credentials",
	"credentials", "credentials.json", "hosts.yml",
}

// Sensitive reports whether a file name matches one of the sensitive
// patterns, ignoring case.
func Sensitive(name string) bool {
	lower := strings.ToLower(name)
	for _, p := range sensitivePatterns {
		if ok, _ := path.Match(p, lower); ok {
			return true
		}
	}
	return false
}
