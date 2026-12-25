package machineexec

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestLargeOutputSpillsTo0600FileWithRuneSafeHeadTailPreview(t *testing.T) {
	t.Parallel()
	spillDir := filepath.Join(t.TempDir(), "spills")
	r := newRoot()
	headMarker := "HEAD_START_中文前缀\n"
	middle := strings.Repeat("中间日志行-数据内容-0123456789\n", 400)
	tailMarker := "TAIL_ROOT_CAUSE_EXIT_42\n"
	fullStdout := headMarker + middle + tailMarker
	fullStderr := "ERR_HEAD\n" + strings.Repeat("错误详情中文输出\n", 120) + "ERR_TAIL_FATAL"
	r.answer = proto.MachineExecResult{
		ExitCode:   42,
		DurationMS: 88,
		Stdout:     fullStdout,
		Stderr:     fullStderr,
	}
	d := r.domain()
	d.d.SpillDir = spillDir
	d.d.SpillThreshold = 1024

	out, err := d.Run(context.Background(), mainCaller, json.RawMessage(`{"machine":"mac","command":"big-cmd"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(out) {
		t.Fatal("preview JSON is not valid UTF-8")
	}
	var got struct {
		Machine         string `json:"machine"`
		ExitCode        int    `json:"exit_code"`
		Stdout          string `json:"stdout"`
		Stderr          string `json:"stderr"`
		OutputTruncated bool   `json:"output_truncated"`
		OutputFile      string `json:"output_file"`
		StdoutBytes     int    `json:"stdout_bytes"`
		StdoutLines     int    `json:"stdout_lines"`
		StderrBytes     int    `json:"stderr_bytes"`
		StderrLines     int    `json:"stderr_lines"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if !got.OutputTruncated || got.OutputFile == "" || !filepath.IsAbs(got.OutputFile) {
		t.Fatalf("expected spilled output file, got %+v", got)
	}
	if got.ExitCode != 42 || got.StdoutBytes != len(fullStdout) || got.StdoutLines != 402 ||
		got.StderrBytes != len(fullStderr) || got.StderrLines != 122 {
		t.Fatalf("stats mismatch: %+v", got)
	}
	for _, want := range []string{"HEAD_START_中文前缀", "… [omitted ", "TAIL_ROOT_CAUSE_EXIT_42"} {
		if !strings.Contains(got.Stdout, want) {
			t.Errorf("stdout preview missing %q:\n%s", want, got.Stdout)
		}
	}
	for _, want := range []string{"ERR_HEAD", "… [omitted ", "ERR_TAIL_FATAL"} {
		if !strings.Contains(got.Stderr, want) {
			t.Errorf("stderr preview missing %q:\n%s", want, got.Stderr)
		}
	}
	if !utf8.ValidString(got.Stdout) || !utf8.ValidString(got.Stderr) {
		t.Fatal("clipped stdout/stderr contains broken UTF-8")
	}
	if runtime.GOOS != "windows" {
		dirInfo, err := os.Stat(spillDir)
		if err != nil {
			t.Fatal(err)
		}
		if perm := dirInfo.Mode().Perm(); perm != 0o700 {
			t.Fatalf("spill dir perm = %o, want 0700", perm)
		}
		fileInfo, err := os.Stat(got.OutputFile)
		if err != nil {
			t.Fatal(err)
		}
		if perm := fileInfo.Mode().Perm(); perm != 0o600 {
			t.Fatalf("spill file perm = %o, want 0600", perm)
		}
	}
	raw, err := os.ReadFile(got.OutputFile)
	if err != nil {
		t.Fatal(err)
	}
	content := string(raw)
	if !strings.Contains(content, fullStdout) || !strings.Contains(content, fullStderr) {
		t.Fatalf("spill file missing full output (%d bytes)", len(raw))
	}
}

func TestSmallOutputDoesNotSpillAndSymlinkDirFailsOpen(t *testing.T) {
	t.Parallel()
	spillDir := filepath.Join(t.TempDir(), "spills")
	r := newRoot()
	r.answer = proto.MachineExecResult{ExitCode: 0, Stdout: "small output\n"}
	d := r.domain()
	d.d.SpillDir = spillDir
	d.d.SpillThreshold = 1024

	out, err := d.Run(context.Background(), mainCaller, json.RawMessage(`{"machine":"mac","command":"echo hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "output_file") || strings.Contains(out, "output_truncated") {
		t.Fatalf("small output unexpectedly spilled: %s", out)
	}
	if _, err := os.Stat(spillDir); !os.IsNotExist(err) {
		t.Fatalf("spill dir should not be created for small outputs: %v", err)
	}

	// Refuse writing into a symlinked spill directory, failing open with bounded preview + error field.
	if runtime.GOOS != "windows" {
		target := t.TempDir()
		link := filepath.Join(t.TempDir(), "symlink-spill")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		r.answer = proto.MachineExecResult{ExitCode: 1, Stdout: strings.Repeat("中文行\n", 400)}
		d.d.SpillDir = link
		out, err := d.Run(context.Background(), mainCaller, json.RawMessage(`{"machine":"mac","command":"big"}`))
		if err != nil {
			t.Fatalf("expected fail-open preview, got err: %v", err)
		}
		if !strings.Contains(out, `"output_truncated":true`) || !strings.Contains(out, `"output_file_error"`) || strings.Contains(out, `"output_file":`) {
			t.Fatalf("symlink dir response = %s", out)
		}
	}
}
