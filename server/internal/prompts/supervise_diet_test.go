package prompts

import (
	"strings"
	"testing"
)

func TestReportToolsAndRolesStateTheReportLimit(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"report_to_supervisor", "leader_report_to_supervisor"} {
		if d := Tool(name).Description; !strings.Contains(d, "Hard rule: text is at most 300 characters of") ||
			!strings.Contains(d, "long proof goes in criteri") {
			t.Errorf("%s lacks the report limit: %q", name, d)
		}
	}
	if !strings.Contains(RenderTaskWorker(), "report_to_supervisor: 300 chars max") ||
		!strings.Contains(RenderTaskLeader(TaskLeader{Language: "English"}), "report_to_supervisor in 300 chars max") {
		t.Error("the worker and supervisor roles lack the report limit")
	}
}
