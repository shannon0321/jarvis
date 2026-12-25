package knowledge

import (
	"strings"
	"testing"
)

func TestRedactionPreservesPlaceholdersAndOrdinaryConfigurationText(t *testing.T) {
	t.Parallel()
	text := "The bearer credential goes here.\n" +
		"token=`readFromEnvironment()`\n" +
		"APP_SECRET=<set locally>\n" +
		"API_TOKEN=${RUNTIME_TOKEN}\n" +
		"password: sample-password\n" +
		"https://localhost:8080@invalid.example.test"
	if got := redact(text, ""); got != text {
		t.Fatalf("ordinary text changed: %q", got)
	}
}

func TestRedactionKeepsEvidenceKeysAndMasksCredentialValues(t *testing.T) {
	t.Parallel()
	value := strings.Repeat("p9Jk7tQ2", 3)
	text := "Bearer " + value + "\nACCESS_TOKEN=" + value + "\n" +
		"password: " + value + "\n" +
		"https://owner:" + value + "@git.example.test/repo\n" +
		"-----BEGIN PRIVATE " + "KEY-----\n" + value + "\n-----END PRIVATE KEY-----"
	got := redact(text, "")
	want := "Bearer [REDACTED_TOKEN]\nACCESS_TOKEN=[REDACTED_SECRET]\n" +
		"password: [REDACTED_SECRET]\nhttps://[REDACTED]@git.example.test/repo\n[REDACTED_PRIVATE_KEY]"
	if got != want {
		t.Fatalf("credential redaction markers or key names differ")
	}
}
