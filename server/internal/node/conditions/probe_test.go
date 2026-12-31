package conditions

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestCommandRequiresAnOwnerConfiguredNameAndEvaluatesAssertions(t *testing.T) {
	t.Parallel()
	runs := 0
	d := New(Dependencies{
		Environment: func(string) string { return `{"read":["/example/probe"]}` },
		Run: func(_ context.Context, argv []string) (int, string, error) {
			runs++
			if len(argv) != 1 || argv[0] != "/example/probe" {
				t.Fatalf("unexpected command %q", argv)
			}
			return 3, `{"ready":true}`, nil
		},
	})
	code := 3
	p := proto.ConditionProbe{Kind: "command", Command: "read", Exit: &code, Pattern: "ready", Pointer: "/ready", Equals: json.RawMessage("true")}
	result, err := d.Probe(t.Context(), p, nil)
	if err != nil || !result.Matched || result.State != "exit:3" {
		t.Fatalf("sample %+v, %v", result, err)
	}
	p.Command = "read ; other"
	if _, err := d.Probe(t.Context(), p, nil); err == nil || runs != 1 {
		t.Fatalf("unconfigured command executed, runs=%d, err=%v", runs, err)
	}
}

func TestProcessAndFileSamplesObserveExitCreationMtimeAndLogText(t *testing.T) {
	t.Parallel()
	d := New(Dependencies{Process: func(pid int) (bool, string) { return pid == 10, "generation" }})
	for _, p := range []proto.ConditionProbe{{Kind: "process", PID: 10}, {Kind: "process", PID: 11}} {
		result, err := d.Probe(t.Context(), p, nil)
		if err != nil || result.Matched != (p.PID == 11) {
			t.Fatalf("process %+v: %+v, %v", p, result, err)
		}
	}
	path := filepath.Join(t.TempDir(), "sample.log")
	file := func(string) (*os.File, fs.FileInfo, error) {
		f, err := os.Open(path)
		if err != nil {
			return nil, nil, err
		}
		st, err := f.Stat()
		return f, st, err
	}
	p := proto.ConditionProbe{Kind: "file", Path: path, Action: "exists"}
	if result, err := d.Probe(t.Context(), p, file); err != nil || result.State != "missing" || result.Matched {
		t.Fatalf("missing sample %+v, %v", result, err)
	}
	if err := os.WriteFile(path, []byte("ready\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"exists", "mtime", "log"} {
		p.Action, p.Pattern = action, "^ready"
		result, err := d.Probe(t.Context(), p, file)
		if err != nil || action == "mtime" && result.Value == "" || action != "mtime" && !result.Matched {
			t.Fatalf("%s sample %+v, %v", action, result, err)
		}
	}
}

func TestACommandTakesBoundedPerWatchArgumentsAfterItsConfiguredOnes(t *testing.T) {
	t.Parallel()
	var got []string
	d := New(Dependencies{
		Environment: func(string) string { return `{"delivery_link":["/example/link-state","--json"]}` },
		Run: func(_ context.Context, argv []string) (int, string, error) {
			got = argv
			return 0, `{"artifact":{"state":"open"}}`, nil
		},
	})
	p := proto.ConditionProbe{Kind: "command", Command: "delivery_link", Pointer: "/artifact",
		Args: []string{"pull_request", "7", "https://code.example.com/team/repo/pull/7"}}
	sample, err := d.Probe(t.Context(), p, nil)
	if err != nil || sample.Value != `{"state":"open"}` {
		t.Fatalf("sample %+v, %v", sample, err)
	}
	want := []string{"/example/link-state", "--json", "pull_request", "7", "https://code.example.com/team/repo/pull/7"}
	if !slices.Equal(got, want) {
		t.Fatalf("argv %q, want %q", got, want)
	}
	for _, bad := range [][]string{{"--output=/tmp/x"}, {"a\nb"}, {""}, make([]string, maxArgs+1)} {
		got = nil
		p.Args = bad
		if _, err := d.Probe(t.Context(), p, nil); err == nil || got != nil {
			t.Fatalf("arguments %q ran %q (%v)", bad, got, err)
		}
	}
	// The configured arguments stay as configured for the next probe.
	p.Args = []string{"issue", "8", "https://code.example.com/team/repo/issues/8"}
	if _, err := d.Probe(t.Context(), p, nil); err != nil || len(got) != 5 || got[2] != "issue" || len(d.commands["delivery_link"]) != 2 {
		t.Fatalf("argv %q, err %v", got, err)
	}
}

func TestConfiguredAndProbeNotConfiguredCode(t *testing.T) {
	t.Parallel()
	var nilDomain *Domain
	if nilDomain.Configured(nodeproto.DeliveryLinkCommand) {
		t.Fatal("nil domain reported configured command")
	}
	absPath := filepath.Join(t.TempDir(), "link-state")
	env, err := json.Marshal(map[string][]string{
		nodeproto.DeliveryLinkCommand: {absPath, "--json"},
		"relative":                    {"relative/cmd"},
		"empty":                       {},
	})
	if err != nil {
		t.Fatal(err)
	}
	d := New(Dependencies{Environment: func(string) string { return string(env) }})
	if !d.Configured(nodeproto.DeliveryLinkCommand) {
		t.Fatal("valid absolute command reported unconfigured")
	}
	for _, name := range []string{"relative", "empty", "missing"} {
		if d.Configured(name) {
			t.Fatalf("%q reported configured", name)
		}
		_, err := d.Probe(t.Context(), proto.ConditionProbe{Kind: "command", Command: name}, nil)
		coded := rpc.ErrorFrom(err)
		if coded == nil || coded.Code != nodeproto.CodeProbeNotConfigured || coded.Message != "probe is not configured on this node" {
			t.Fatalf("%q error = %v (coded=%+v), want %q", name, err, coded, nodeproto.CodeProbeNotConfigured)
		}
	}
}
