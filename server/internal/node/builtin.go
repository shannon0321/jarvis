package node

// Built-in programs (#1830 steps 5 and 6 and "How iMessage uses it"): the
// extensions cua (Cua Driver on this Mac), ego (ego lite) and imessage (this Mac's Messages, read-only) are programs on
// computers like any extension's, but they run in this process, not as a package the hub sends. A hub that sees them
// in node.info's builtin_programs asks them over plugin.node.call {id, method, params}; one from before asks by their
// old names (computer.<method>, browser.<method>, and for imessage connector.<method>), which stay. Both go through
// builtinCall: the same code answers either way.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/node/computeruse"
	"github.com/shannon0321/jarvis/server/internal/node/cuadriver"
	"github.com/shannon0321/jarvis/server/internal/node/nodekit"
	"github.com/shannon0321/jarvis/server/internal/node/statusprobe"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// builtinPrograms are the built-in programs' ids (node.info's builtin_programs) and the prefix of their old method
// names that legacyBuiltinCall answers ("" for imessage: its old names, connector.*, have a case of their own in
// handle, and its methods keep those names over plugin.node.call, as the connector protocol has them).
var builtinPrograms = map[string]string{"cua": "computer.", "ego": "browser.", "imessage": ""}

// builtinProgramIDs is builtin_programs, in a fixed order.
var builtinProgramIDs = []string{"cua", "ego", "imessage"}

// errNoBuiltinMethod is a method the built-in program does not have.
var errNoBuiltinMethod = errors.New("no such method")

// builtinCall answers method of the built-in program id (cua: status, call, install, grant, cancel, clipboard, cursor,
// nolock, lock; ego: status, install, open, cancel, call, cookies.list, cookies.import, cookies.clear).
func (ph *pluginHost) builtinCall(ctx context.Context, id, method string, params json.RawMessage, lcu *computeruse.Connection) (any, error) {
	d := ph.computer
	switch id {
	case "cua":
		switch method {
		case "status":
			return d.ComputerStatus(ctx, params), nil
		case "call":
			return d.ComputerCall(ctx, params, lcu)
		case "install", "grant":
			if err := d.StartComputerJob(method, params); err != nil {
				return nil, err
			}
			return d.ComputerStatus(ctx, params), nil
		case "cancel":
			d.CancelComputerInstall()
			return d.ComputerStatus(ctx, params), nil
		case "clipboard": // the live screen's clipboard: text RFB cannot carry (Chinese), and reading it (clipboard.go)
			return macClipboard(ctx, params)
		case "cursor": // "Show the agent's cursor": Cua Driver's daemon with or without its cursor overlay (cua_extras.go)
			return d.SetCursor(ctx, params)
		case "nolock": // "Don't auto-lock while the extension is on", said again by the hub every few minutes (awake.go)
			var p struct {
				On bool `json:"on"`
			}
			_ = json.Unmarshal(params, &p)
			noLock.set(p.On)
			return map[string]any{"held": noLock.held()}, nil
		case "lock": // "Lock" from the app, after a one-tap unlock (awake.go)
			if err := lockScreen(ctx); err != nil {
				return nil, err
			}
			return d.ComputerStatus(ctx, params), nil
		}
	case "ego":
		switch method {
		case "status":
			return d.BrowserStatus(ctx), nil
		case "install", "open":
			if err := d.StartBrowserJob(method); err != nil {
				return nil, err
			}
			return d.BrowserStatus(ctx), nil
		case "cancel":
			d.CancelBrowserInstall()
			return d.BrowserStatus(ctx), nil
		case "call":
			return d.BrowserCall(ctx, params)
		case "cookies.list", "cookies.import", "cookies.clear":
			return d.BrowserCookies(ctx, "browser."+method, params)
		}
	case "imessage":
		switch method {
		case "connector.list", "connector.chats", "connector.older": // connectors.go
			return localConnector(ctx, method, params)
		}
	}
	return nil, errNoBuiltinMethod
}

// legacyBuiltinCall answers a built-in program's method by its old name (computer.status, browser.call…), for a hub
// from before builtin_programs; a name it does not have is an unknown method, as it was.
func (n *Node) legacyBuiltinCall(ctx context.Context, method string, params json.RawMessage) (any, error) {
	for id, prefix := range builtinPrograms {
		if prefix == "" {
			continue
		}
		if short, ok := strings.CutPrefix(method, prefix); ok {
			ph := n.residentPlugins()
			out, err := ph.builtinCall(ctx, id, short, params, n.lcuConnectionFor(ph.computer))
			if errors.Is(err, errNoBuiltinMethod) {
				return nil, fmt.Errorf("unknown method %s", method)
			}
			return out, err
		}
	}
	return nil, fmt.Errorf("unknown method %s", method)
}

// callBuiltin is plugin.node.call for a built-in program: its answer as the JSON a program's would be.
func (ph *pluginHost) callBuiltin(ctx context.Context, id, method string, params json.RawMessage, lcu *computeruse.Connection) (json.RawMessage, error) {
	out, err := ph.builtinCall(ctx, id, method, params, lcu)
	if errors.Is(err, errNoBuiltinMethod) {
		return nil, &rpc.Error{Code: extension.CodeUnknownMethod, Message: "unknown method " + method + " of the built-in program " + id}
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func newComputerUse(logf func(string, ...any), host computeruse.Host) *computeruse.Service {
	return computeruse.New(computeruse.Dependencies{
		CUAOutput: computeruse.CUAOutput{Version: cuadriver.Version, DaemonRunning: cuadriver.DaemonRunning,
			Permissions: cuadriver.Permissions, Ended: cuadriver.Ended},
		Now: time.Now, PlistString: plistString, Host: host, KeepAwake: awake.operated,
		Screenshot: nodekit.ScreenshotImage, FittedScreenshot: nodekit.FittedScreenshot,
		PrepareInstaller: killGroupOnCancel, Environment: os.Environ, Logf: logf,
		BrowserProbe: statusprobe.New[computeruse.BrowserProbe](time.Minute, time.Now),
	})
}

func computerScreenStatus(ctx context.Context) computeruse.ScreenStatus {
	sharing, cursor := screenSharing(ctx)
	return computeruse.ScreenStatus{
		Sharing: sharing, Cursor: cursor, Displays: screenDisplays(ctx, sharing),
		Video: screenVideoStatus(ctx),
	}
}
