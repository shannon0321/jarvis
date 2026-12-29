package computeruse

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/imagefit"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type immediateProbe struct{}

func (immediateProbe) Get(ctx context.Context, bin string, run func(context.Context, string) BrowserProbe) BrowserProbe {
	if bin == "" {
		return BrowserProbe{}
	}
	return run(ctx, bin)
}

func testService(t *testing.T) *Service {
	t.Helper()
	absent := func() string { return "" }
	return serviceWithHost(t, Host{
		Home: t.TempDir(), CUABin: absent, LCUBin: absent, EgoApp: absent,
		Desktop: func(context.Context) string { return "" },
		Screen:  func(context.Context) ScreenStatus { return ScreenStatus{} },
	})
}

func serviceWithHost(t *testing.T, host Host) *Service {
	t.Helper()
	return New(Dependencies{
		CUAOutput: CUAOutput{
			DaemonRunning: func(out string) bool { return strings.Contains(out, "daemon is running") },
			Ended:         func(err error) bool { return strings.Contains(err.Error(), "session has ended") },
		},
		Now: time.Now, Host: host,
		KeepAwake: func() {}, PlistString: func(context.Context, string, string) string { return "" },
		Environment: os.Environ, Logf: t.Logf, BrowserProbe: immediateProbe{},
		Screenshot: func(path string) *proto.Image {
			data, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			return imagefit.Compress(data, 0)
		},
		FittedScreenshot: func(path string) *proto.Image {
			data, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			return imagefit.Compress(data, imagefit.MaxSide)
		},
		PrepareInstaller: func(cmd *exec.Cmd) {
			cmd.SysProcAttr = osproc.SessionGroupAttr()
			cmd.Cancel = func() error { return osproc.StopGroup(cmd.Process.Pid, true) }
			cmd.WaitDelay = 2 * time.Second
		},
	})
}

func TestBrowserStatusReportsTheScreenSnapshot(t *testing.T) {
	svc := testService(t)
	svc.home = t.TempDir()
	svc.egoApp = func() string { return "" }
	checked := time.Date(2025, time.January, 2, 3, 4, 5, 0, time.FixedZone("test", 3600))
	snapshot := ScreenStatus{
		Sharing: true, Cursor: true,
		Displays: []proto.Display{{ID: 4, Width: 2560, Height: 1440, Main: true, Scale: 2}},
		Video:    &proto.ScreenVideo{Version: 2, Permission: "granted"},
	}
	calls := 0
	svc.screen = func(context.Context) ScreenStatus {
		calls++
		return snapshot
	}
	svc.now = func() time.Time {
		if calls != 1 {
			t.Fatalf("status read the clock after %d screen snapshots, want one", calls)
		}
		return checked
	}
	got := svc.BrowserStatus(t.Context())
	if !got.ScreenSharing || !got.ScreenCursor || !slices.Equal(got.Displays, snapshot.Displays) ||
		got.ScreenVideo != snapshot.Video {
		t.Fatalf("screen status mismatch: %+v", got)
	}
	if got.Checked != checked.UTC() {
		t.Fatalf("checked = %v, want %v", got.Checked, checked.UTC())
	}
}
