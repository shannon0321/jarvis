package screen

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// secretRE are password prompts as the last line of a screen. Deliberately narrow (after Ovis's secret-prompt.ts):
// prose that mentions passwords must not turn a card into a password field.
var secretRE = []*lazyre.Regexp{
	lazyre.New(`(?i)^\[sudo\] password for [^:\s]+:$`),
	// su; ssh's me@host's password:
	lazyre.New(`(?i)^(?:\S+'s )?password:$`),
	// ssh keys, gpg
	lazyre.New(`(?i)^enter passphrase(?: for (?:key )?.+)?:$`),
	// hardware tokens
	lazyre.New(`(?i)^(?:enter )?(?:pin|passcode)(?: for .+)?:$`),
	// git over https: Password for 'https://me@host':
	lazyre.New(`(?i)^password for (?:'[^']+'|[^\s:']+):$`),
	lazyre.New(`(?i)^\S+@\S+ password:$`),
	// mysql -p, passwd, ssh-keygen, ansible-vault, openssl (Verifying - ...), keytool: Enter password:,
	// Retype new password:, Enter same passphrase again:, Vault password:, Enter PEM pass phrase:, Password (again):
	lazyre.New(`(?i)^(?:verifying - )?(?:(?:enter|retype|re-enter|confirm|repeat|verify)\s+)?(?:(?:new|current|old|same|your)\s+)?` +
		`(?:(?:pem|keystore|key|vault|unix|ldap|database|import|export)\s+)?(?:password|passphrase|pass phrase)(?:\s*\([^)]*\))?(?:\s+again)?:$`),
	// psql: Password for user postgres:
	lazyre.New(`(?i)^password for user [^\s:]+:$`),
}

var commandCode = lazyre.New(`(?i)^(?:please )?(?:(?:enter|type|provide|input) (?:the |your |a )?)?(?:(?:verification|authentication|authorization|login|sign-in|security|one[- ]time|two[- ]factor|2fa|mfa) code|(?:one[- ]time )?password \(otp\)|one[- ]time password|otp)(?: for [^:\r\n]+)?[:?]$`)
var commandConfirm = lazyre.New(`(?i)^(?:.+\s)?(?:\[(?:y/n|n/y)\]|\(yes/no(?:/\[fingerprint\])?\))\s*[:?]?$`)

// CommandPrompt recognizes an input request at the active end of a command's pane.
// Only a fixed category may be copied into session metadata.
func CommandPrompt(visible string) string {
	line := strings.TrimSpace(Plain(visible))
	line = strings.TrimSpace(line[strings.LastIndexByte(line, '\n')+1:])
	switch {
	case SecretPrompt(line):
		return "Password:"
	case commandCode.MatchString(line):
		return "Verification code:"
	case commandConfirm.MatchString(line):
		return "Confirmation (yes/no)"
	}
	return ""
}

// SecretPrompt: the screen ends in a password prompt, where what is typed must not be kept or logged.
func SecretPrompt(plain string) bool {
	lines := strings.Split(strings.ReplaceAll(plain, "\r", ""), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(strings.ReplaceAll(lines[i], " ", " "))
		if t == "" {
			continue
		}
		for _, re := range secretRE {
			if re.MatchString(t) {
				return true
			}
		}
		return false
	}
	return false
}
