package agentguard

import "testing"

func TestAQualifiedSessionSplitsOnlyMachineAndSession(t *testing.T) {
	t.Parallel()
	for ref, want := range map[string][3]string{
		"desk/agy-1234abcd":   {"desk", "agy-1234abcd", "true"},
		" desk / agy-1 ":      {"desk", "agy-1", "true"},
		"agy-1234abcd":        {"", "", "false"},
		"/agy-1":              {"", "", "false"},
		"desk/":               {"", "", "false"},
		"desk/agy-1/children": {"", "", "false"},
	} {
		m, s, ok := QualifiedSession(ref)
		if ok != (want[2] == "true") || ok && (m != want[0] || s != want[1]) {
			t.Errorf("%q: %q %q %v", ref, m, s, ok)
		}
	}
}
