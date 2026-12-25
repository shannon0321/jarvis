package turnmodel

import (
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A command's kind comes from the programs the shell runs and their arguments, not from words anywhere in the line:
// wrappers and interpreters are looked through, quoted text and file names are no programs, and the most telling
// kind of a line that does several things wins.
func TestCommandKindReadsTheProgramsTheShellRuns(t *testing.T) {
	for _, kind := range commandKinds {
		if !slices.Contains(proto.LifecycleActivityClasses, kind) {
			t.Errorf("kind %q is no lifecycle class", kind)
		}
	}
	for cmd, want := range map[string]string{
		"cd server && go build ./... && go test ./internal/hub": "test",
		"gh run watch 99 && go test ./...":                      "ci",
		"go test ./... 2>&1 | tail -20":                         "test",
		"sudo -E go test ./...":                                 "test",
		"timeout 300 npx vitest run src/a.test.ts":              "test",
		"python3 -m pytest -q tests/":                           "test",
		"uv run pytest":                                         "test",
		"bash -lc 'make test'":                                  "test",
		"sh scripts/test/tier0.sh":                              "test",
		"./gradlew :app:connectedDebugAndroidTest":              "test",
		"yarn test:unit":                                        "test",
		"git -C ../repo push origin main":                       "push",
		"xcrun simctl boot 'iPhone 16'":                         "simulator",
		"gh api graphql -f query='{statusCheckRollup}'":         "ci",
		"while ! curl -s localhost:3000; do sleep 2; done":      "waiting",
		"cat scripts/release.sh":                                "read_files",
		"echo 'go test ./... && git push'":                      "",
		"grep -rn deploy.sh .":                                  "search_code",
		"ls | head -5":                                          "",
		"echo done; sleep 5":                                    "",
		"python3 -c 'import os'":                                "",
		"git commit -m 'run go test'":                           "commit",
		"if (":                                                  "",
	} {
		if got := CommandKind(cmd); got != want {
			t.Errorf("CommandKind(%q) = %q, want %q", cmd, got, want)
		}
	}
}
