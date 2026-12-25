package dlp

import "testing"

func TestCredentialsAreFoundAndProseIsNot(t *testing.T) {
	secrets := []string{
		"-----BEGIN OPENSSH PRIVATE " + "KEY-----\nabc",
		"key AKIAABCDEFGHIJKLMNOP here",
		"use ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"token sk-abcdefghijklmnopqrstuvwx",
		"Authorization: Bearer abcdefghijkl",
		"curl -H 'Bearer abcdefghijklmnopqrstuvwxyz012345'",
		"jwt eyJhbGciOiJIUzI1NiJ9." + "eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N",
		"password: hunter2hunter2",
		"api_key=abcdef123456",
	}
	for _, s := range secrets {
		if !HasCredential(s) || Scan(s) != Credential {
			t.Errorf("%q was not recognised as a credential", s)
		}
	}
	prose := []string{
		"Please review the pull request and leave a short summary.",
		"The bearer of this note will pick up the package.",
		"What is the password policy for new accounts?",
		"Remind the team about the review at 3pm.",
	}
	for _, s := range prose {
		if got := Scan(s); got != "" {
			t.Errorf("%q was flagged as %s", s, got)
		}
	}
}

func TestHomePathsAreFound(t *testing.T) {
	for _, s := range []string{"see /Users/someone/notes.txt", `C:\Users\someone\x`, "cat ~/.ssh/id_ed25519", "/root/.bashrc"} {
		if Scan(s) != Path {
			t.Errorf("%q was not recognised as a private path", s)
		}
	}
	if Scan("see /usr/local/bin and /tmp/x") != "" {
		t.Error("system paths were flagged")
	}
}
