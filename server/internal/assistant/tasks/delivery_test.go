package tasks

import (
	"testing"
)

func TestTaskFilePaths(t *testing.T) {
	t.Parallel()
	reported := []string{" /tmp/report.md ", "~/manual.pdf", "relative.txt", "/tmp/report.md", "/tmp/chart.png", "/tmp/extra.zip"}
	got := taskFilePaths(reported)
	want := []string{"/tmp/report.md", "~/manual.pdf", "/tmp/chart.png", "/tmp/extra.zip"}
	if len(got) != len(want) {
		t.Fatalf("paths: %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("paths: %q, want %q", got, want)
		}
	}
}

func TestTaskFilePathsMost(t *testing.T) {
	t.Parallel()
	var reported []string
	for i := 0; i < taskFilesMost+3; i++ {
		reported = append(reported, "/tmp/f"+string(rune('a'+i)))
	}
	if got := taskFilePaths(reported); len(got) != taskFilesMost {
		t.Fatalf("paths: %d, want %d", len(got), taskFilesMost)
	}
}
