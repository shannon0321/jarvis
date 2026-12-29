package computeruse

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type ScreenStatus struct {
	Sharing, Cursor bool
	Displays        []proto.Display
	Video           *proto.ScreenVideo
}

type BrowserProbe struct {
	Ready bool
	Note  string
}

// ProbeCache memoizes the browser's read-only readiness check.
type ProbeCache interface {
	Get(context.Context, string, func(context.Context, string) BrowserProbe) BrowserProbe
}

// CUAOutput decodes the Cua Driver's CLI replies and session errors.
type CUAOutput struct {
	Version       func(string) string
	DaemonRunning func(string) bool
	Permissions   func(string) (accessibility, screenRecording string)
	Ended         func(error) bool
}

// Host supplies the local desktop and driver probes. Probing can start a CLI or contact a running service.
type Host struct {
	Home                   string
	CUABin, LCUBin, EgoApp func() string
	Desktop                func(context.Context) string
	Screen                 func(context.Context) ScreenStatus
}

func LocalHost(screen func(context.Context) ScreenStatus) Host {
	home, _ := os.UserHomeDir()
	return Host{
		Home: home, Screen: screen, Desktop: desktop,
		CUABin: func() string { return findCua(home) },
		LCUBin: func() string { return findLCU(home) },
		EgoApp: func() string { return findEgoApp(home) },
	}
}

type Dependencies struct {
	CUAOutput        CUAOutput
	PlistString      func(context.Context, string, string) string
	Now              func() time.Time
	Host             Host
	KeepAwake        func()
	Screenshot       func(string) *proto.Image
	FittedScreenshot func(string) *proto.Image
	PrepareInstaller func(*exec.Cmd)
	BrowserProbe     ProbeCache
	Environment      func() []string
	Logf             func(string, ...any)
}

// Service owns the desktop drivers and their background jobs. An LCU connection
// separately owns its child process and approval routing.
type Service struct {
	cuaOutput                    CUAOutput
	plistString                  func(context.Context, string, string) string
	now                          func() time.Time
	screen                       func(context.Context) ScreenStatus
	desktop                      func(context.Context) string
	keepAwake                    func()
	screenshot, fittedScreenshot func(string) *proto.Image
	killGroupOnCancel            func(*exec.Cmd)
	cookieLog                    func(string, ...any)
	environment                  func() []string

	cuaJob, egoJob jobSlot
	egoProbe       ProbeCache
	cursorOff      atomic.Bool

	installOS, installArch, home         string
	cuaBin, lcuBin, egoApp, egoDMG       func() string
	openPath, clickSoundFile, afplayPath string
	cuaDaemonArgs                        func(context.Context) (string, bool)
	chatgptApp                           func() bool
	cuaInstallBase, lcuReleaseAPI        string
	lcuInstallRun                        func(context.Context, string) error
	lcuForwardingWrapperHashes           []string
	lcuCommand                           func() (string, []string)
	verifyEgoApp                         func(context.Context, string) error
	runEgo                               func(context.Context, string, string) (map[string]json.RawMessage, error)
}

func New(deps Dependencies) *Service {
	host := deps.Host
	d := &Service{
		cuaOutput:   deps.CUAOutput,
		plistString: deps.PlistString,
		now:         deps.Now, screen: host.Screen, desktop: host.Desktop, keepAwake: deps.KeepAwake, screenshot: deps.Screenshot,
		fittedScreenshot: deps.FittedScreenshot, killGroupOnCancel: deps.PrepareInstaller,
		egoProbe: deps.BrowserProbe, cookieLog: deps.Logf, environment: deps.Environment,
		cuaJob: jobSlot{now: deps.Now}, egoJob: jobSlot{now: deps.Now},
		installOS: runtime.GOOS, installArch: runtime.GOARCH, home: host.Home,
		cuaBin: host.CUABin, lcuBin: host.LCUBin, egoApp: host.EgoApp,
		egoDMG: egoDMG, verifyEgoApp: checkEgoApp,
		openPath: "/usr/bin/open", clickSoundFile: "/System/Library/Sounds/Tink.aiff", afplayPath: "/usr/bin/afplay",
		cuaDaemonArgs: runningCuaDaemon, cuaInstallBase: "https://cua.ai/driver/",
		lcuReleaseAPI:              "https://api.github.com/repos/amontlabs/lcu/releases/latest",
		lcuForwardingWrapperHashes: forwardingWrapperHashes(),
	}
	d.chatgptApp, d.runEgo = d.findChatGPT, d.runEgoCommand
	d.lcuCommand = func() (string, []string) { return d.lcuBin(), nil }
	d.lcuInstallRun = d.runLCUInstaller
	return d
}

func (d *Service) ComputerStatus(ctx context.Context, params json.RawMessage) proto.Computer {
	return d.computerStatusFor(ctx, computerBackend(params))
}

func (d *Service) ComputerCall(ctx context.Context, params json.RawMessage, lcu *Connection) (*proto.ComputerResult, error) {
	if !d.useLCU(computerBackend(params)) {
		return d.computerCall(ctx, params)
	}
	if lcu == nil {
		return nil, errors.New("LCU is not connected to the hub yet, so the confirmation card cannot be sent")
	}
	return lcu.computerCall(ctx, params)
}

func (d *Service) StartComputerJob(kind string, params json.RawMessage) error {
	backend := computerBackend(params)
	run := d.installCua
	if kind == "grant" {
		if backend == "lcu" {
			return errors.New("LCU 用 ChatGPT 应用自己的权限，第一次使用时在这台 Mac 上允许，不用单独授权")
		}
		run = d.grantCua
	} else if backend == "lcu" {
		run = d.installLCU
	}
	return d.startJob(kind, run)
}

func (d *Service) CancelComputerInstall() { d.cancelJob() }

func (d *Service) StartBrowserJob(kind string) error {
	run := d.installEgo
	if kind == "open" {
		run = d.openEgo
	}
	return d.egoJob.start(kind, run, nil)
}

func (d *Service) CancelBrowserInstall() { d.egoJob.cancelInstall() }

// ReadCUA captures the protected-app gate's local observation under its own driver session.
func (d *Service) ReadCUA(ctx context.Context, tool string, args map[string]any) (json.RawMessage, bool) {
	params, _ := json.Marshal(map[string]any{"tool": tool, "args": args, "session": gateSession})
	res, err := d.computerCall(ctx, params)
	if err != nil || res == nil || len(res.Output) == 0 {
		return nil, false
	}
	return res.Output, true
}
