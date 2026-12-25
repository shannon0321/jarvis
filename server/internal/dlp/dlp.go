// Package dlp is the outbound red line every message Persona sends to an external collaborating Agent
// (assistant/peera2a) passes. It recognises credentials and keys, and local home or configuration paths, without a
// model and without matching ordinary prose.
package dlp

import "github.com/shannon0321/jarvis/server/internal/lazyre"

// The kinds of finding.
const (
	Credential = "credential"
	Path       = "path"
)

// Compiled on first use (lazyre); none matches a word in ordinary prose.
var (
	credentialPatterns = []*lazyre.Regexp{
		lazyre.New(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
		lazyre.New(`\bAKIA[0-9A-Z]{16}\b`),
		lazyre.New(`\bgh[pousr]_[A-Za-z0-9]{30,}\b`),
		lazyre.New(`\bgithub_pat_[A-Za-z0-9_]{22,}\b`),
		lazyre.New(`\bxox[abprs]-[A-Za-z0-9-]{10,}\b`),
		lazyre.New(`\bsk-[A-Za-z0-9_-]{20,}\b`),
		lazyre.New(`\bAIza[0-9A-Za-z_-]{35}\b`),
		lazyre.New(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`),
		lazyre.New(`(?i)\bauthorization:\s*(bearer|basic)\s+\S{8,}`),
		lazyre.New(`(?i)\bbearer\s+[A-Za-z0-9._~+/-]{24,}=*`),
		lazyre.New(`(?i)\b(password|passwd|secret|api[_-]?key|access[_-]?token|client[_-]?secret)\s*[:=]\s*\S{6,}`),
	}
	pathPatterns = []*lazyre.Regexp{
		lazyre.New(`(^|[\s"'(=:])/(Users|home)/[^\s/]+/`),
		lazyre.New(`(^|[\s"'(=:])/root/`),
		lazyre.New(`(?i)\b[A-Z]:\\Users\\[^\\\s]+\\`),
		lazyre.New(`(^|[\s"'(=:])~/\.(ssh|aws|gnupg|config|persona)\b`),
	}
)

// HasCredential reports whether text holds what looks like a credential or a key: a private key block, a cloud,
// code-host or chat token, an API key, a JWT, a bearer or basic authorization, or an assigned password or secret.
func HasCredential(text string) bool {
	for _, re := range credentialPatterns {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// HasPrivatePath reports whether text names a local home directory or a configuration folder in one.
func HasPrivatePath(text string) bool {
	for _, re := range pathPatterns {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// Scan is the first red line text crosses: Credential, Path or "" when none.
func Scan(text string) string {
	switch {
	case HasCredential(text):
		return Credential
	case HasPrivatePath(text):
		return Path
	}
	return ""
}
