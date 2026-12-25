package terminal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A synthetic process table: the claude (pid 100), its background commands' shells, what runs under them.
const taskShellArgs = "/bin/zsh -c source /home/me/.claude/shell-snapshots/snapshot-zsh-1-abc.sh 2>/dev/null || true && eval 'x'"

func table(rows ...psRow) map[int]psRow {
	m := map[int]psRow{100: {ppid: 1, age: time.Hour, args: "/usr/local/bin/claude --resume"}}
	for i, r := range rows {
		m[200+i] = r
	}
	return m
}

func row(ppid int, age, cpu time.Duration, args string) psRow {
	return psRow{ppid: ppid, age: age, cpu: cpu, args: args}
}

// What the background commands under a claude do (#6045): only waiting, or working.
func TestJudgeBackground(t *testing.T) {
	const window = 20 * time.Second
	shell := row(100, time.Hour, 0, taskShellArgs) // pid 200
	for _, tc := range []struct {
		name  string
		rows  []psRow
		cpu   map[int]time.Duration // CPU each pid used since the last look
		quiet bool                  // no output for a while
		want  bgVerdict
	}{
		{"a sleep loop", []psRow{shell, row(200, time.Hour, 0, "bash -c until test -f done; do sleep 30; done"), row(201, 12*time.Second, 0, "sleep 30")}, nil, true, bgWaiting},
		{"gh watching checks, printing as it goes", []psRow{shell, row(200, time.Hour, 0, "gh pr checks 12 --watch")}, nil, false, bgWaiting},
		{"gh run watch", []psRow{shell, row(200, time.Hour, 0, "gh run watch 99")}, nil, false, bgWaiting},
		{"tail -f into grep", []psRow{shell, row(200, time.Hour, 0, "tail -F /var/log/app.log"), row(200, time.Hour, 0, "grep --line-buffered ERROR")}, nil, false, bgWaiting},
		{"a loop's probe right now", []psRow{shell, row(200, time.Hour, 0, "bash -c while true; do curl -s example.com; sleep 20; done"), row(201, 3*time.Second, 0, "curl -s example.com")}, nil, true, bgWaiting},
		{"a build", []psRow{shell, row(200, time.Minute, 0, "make -j8"), row(201, 30*time.Second, 0, "cc -c x.c")}, nil, true, bgWorking},
		{"a download", []psRow{shell, row(200, time.Minute, 0, "curl -O https://example.com/big.tar")}, nil, true, bgWorking},
		{"tests running", []psRow{shell, row(200, time.Minute, 0, "go test ./...")}, nil, true, bgWorking},
		{"a script busy on the CPU", []psRow{shell, row(200, time.Hour, 0, "python3 crunch.py")}, map[int]time.Duration{201: 5 * time.Second}, true, bgWorking},
		{"a script asleep, output quiet", []psRow{shell, row(200, time.Hour, 0, "python3 poll.py")}, nil, true, bgWaiting},
		{"a script asleep, output still growing", []psRow{shell, row(200, time.Hour, 0, "python3 poll.py")}, nil, false, bgWorking},
		{"a loop that burns CPU", []psRow{shell, row(200, time.Hour, 0, "bash -c while :; do :; done")}, map[int]time.Duration{201: 15 * time.Second}, true, bgWorking},
		{"no background command: an MCP server alone", []psRow{row(100, time.Hour, 0, "node mcp-server.js")}, nil, true, bgUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := table(tc.rows...)
			prev := map[int]psRow{}
			for pid, r := range now {
				r.age -= window
				r.cpu -= tc.cpu[pid]
				if r.age > 0 {
					prev[pid] = r
				}
			}
			for pid, d := range tc.cpu {
				r := now[pid]
				r.cpu += d
				now[pid] = r
				p := prev[pid]
				p.cpu = 0
				prev[pid] = p
			}
			if got := judgeBackground(100, now, prev, window, tc.quiet); got != tc.want {
				t.Fatalf("%v, want %v", got, tc.want)
			}
		})
	}
}

func TestPSDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"0:00.05":     50 * time.Millisecond, // macOS CPU time
		"12:34.56":    12*time.Minute + 34560*time.Millisecond,
		"00:01:02":    62 * time.Second, // Linux
		"1-02:03:04":  26*time.Hour + 3*time.Minute + 4*time.Second,
		"08-15:01:03": 8*24*time.Hour + 15*time.Hour + time.Minute + 3*time.Second,
		"00:07":       7 * time.Second,
	} {
		if got := psDuration(in); got != want {
			t.Errorf("%q: %v, want %v", in, got, want)
		}
	}
	rows := parsePS([]byte("  100     1   0:01.50 01:00:00 /usr/local/bin/claude --resume\n  200   100   0:00.00    00:07 sleep 30\nnot a row\n"))
	if len(rows) != 2 || rows[200].ppid != 100 || rows[200].args != "sleep 30" || rows[100].cpu != 1500*time.Millisecond || rows[200].age != 7*time.Second {
		t.Fatalf("rows %+v", rows)
	}
}

// The session list asks only for an agent whose turn ended with background commands, and only from the second look on
// (CPU is what was used between two).
func TestBackgroundWaitsOnTheSession(t *testing.T) {
	out := filepath.Join(t.TempDir(), "task.output")
	if err := os.WriteFile(out, []byte("waiting\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(out, old, old)
	looks := 0
	var probe BackgroundWatch
	probe.ps = func() map[int]psRow {
		looks++
		return table(row(100, time.Hour, 0, taskShellArgs), row(200, time.Hour, 0, "bash -c sleep 600"), row(201, time.Hour, 0, "sleep 600"))
	}
	claudes := func() map[string]int { return map[string]int{"s1": 100} }
	s := proto.Session{SessionID: "s1", Status: proto.StatusIdle, Background: []proto.BackgroundTask{{ID: "b1", Kind: "shell", OutputFile: out}}}
	wait := func() bool { return probe.Waits(&s, claudes) }
	if wait() {
		t.Fatal("first look: nothing to compare with yet")
	}
	probe.at = probe.at.Add(-bgWaitEvery) // the next look is due
	if !wait() || looks != 2 {
		t.Fatalf("second look: waiting %v after %d looks", wait(), looks)
	}
	if wait(); looks != 2 {
		t.Fatalf("looked %d times within %v", looks, bgWaitEvery)
	}
	for _, other := range []proto.Session{
		{SessionID: "s1", Status: proto.StatusWorking, Background: s.Background},                         // its turn goes on
		{SessionID: "s1", Status: proto.StatusIdle, Background: []proto.BackgroundTask{{Kind: "agent"}}}, // a subagent is work
		{SessionID: "s1", Status: proto.StatusIdle},
	} {
		if probe.Waits(&other, claudes) {
			t.Errorf("%+v waits", other)
		}
	}
	if !strings.Contains(taskShellArgs, "shell-snapshots/snapshot-") || !taskShell(taskShellArgs) || taskShell("zsh -c make") {
		t.Fatal("task shells are the ones that source Claude Code's snapshot")
	}
}
