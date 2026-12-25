package textfmt

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The shared samples: which replies end in a work report, and the reserved field survives the legacy projection.
func TestSharedWorkReportSamples(t *testing.T) {
	data, err := os.ReadFile("../../../spec/fixtures/work-reports/terminal.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct {
			Name, Text string
			Markdown   bool
		}
	}
	if err := json.Unmarshal(data, &fixture); err != nil || len(fixture.Cases) == 0 {
		t.Fatalf("invalid fixture: %v", err)
	}
	for _, sample := range fixture.Cases {
		t.Run(sample.Name, func(t *testing.T) {
			report, ok := FinalWorkReport(sample.Text)
			if ok != sample.Markdown {
				t.Fatalf("recognized = %v, want %v", ok, sample.Markdown)
			}
			if ok && sample.Name == "reserved-next" && !strings.Contains(report.LegacyText(sample.Text), "- Next: Check the next sample.") {
				t.Fatal("reserved field must survive transport")
			}
		})
	}
}
