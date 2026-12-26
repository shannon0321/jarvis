package androidmcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const phoneInfo = "getprop ro.product.model; dumpsys window policy"

// Handle is registered on the manager's node RPC table.
func (d *Domain) Handle(ctx context.Context, raw json.RawMessage) (proto.AndroidStatus, error) {
	var req proto.AndroidStatusRequest
	if len(raw) > 4096 || json.Unmarshal(raw, &req) != nil {
		return proto.AndroidStatus{}, &rpc.Error{Code: "invalid_params", Message: "invalid Android status parameters"}
	}
	return d.Status(ctx, req)
}

func (d *Domain) Status(ctx context.Context, req proto.AndroidStatusRequest) (proto.AndroidStatus, error) {
	var status proto.AndroidStatus
	if !req.Enabled {
		return status, nil
	}
	status.Enabled = true
	lang := i18n.Resolve(req.Language)
	ctx, cancel := d.clock.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	adb, sdk, err := d.adbPath()
	if err != nil {
		status.State = proto.AndroidMissingADB
		status.Note = i18n.T(lang, "node-android.install_adb")
		return status, nil
	}
	if _, err := d.nodePath(ctx); err != nil || !d.hasInstaller() {
		if ctx.Err() != nil {
			return status, probeFailed()
		}
		status.State = proto.AndroidMissingRuntime
		status.Note = i18n.T(lang, "node-android.install_runtime")
		return status, nil
	}
	env := d.adbEnv(adb, sdk)
	list, err := d.exec.Output(ctx, Command{Path: adb, Args: []string{"devices", "-l"}, Env: env})
	if err != nil || !strings.HasPrefix(string(list), "List of devices attached") {
		return status, probeFailed()
	}
	device := preferredPhone(string(list))
	if device.serial == "" {
		status.State = proto.AndroidUnplugged
		return status, nil
	}
	status.Connection = device.connection
	status.Authorized = &device.authorized
	if !device.authorized {
		status.State = proto.AndroidUnauthorized
		return status, nil
	}
	info, err := d.exec.Output(ctx, Command{Path: adb, Args: []string{"-s", device.serial, "shell", phoneInfo}, Env: env})
	if err != nil {
		return status, probeFailed()
	}
	model, locked, ok := phoneState(string(info))
	if !ok {
		return status, probeFailed()
	}
	status.Model, status.Locked = model, &locked
	status.State, status.Ready = proto.AndroidReady, !locked
	if locked {
		status.State = proto.AndroidLocked
	}
	return status, nil
}

func probeFailed() error {
	return &rpc.Error{Code: nodeproto.CodeAndroidProbeFailed, Message: "Android status could not be verified"}
}

type phone struct {
	serial, connection string
	authorized         bool
}

// Prefer an authorized device, then USB, then the lowest serial. adb's listing order can change.
func preferredPhone(list string) phone {
	var selected phone
	for line := range strings.Lines(list) {
		fields := strings.Fields(line)
		if len(fields) < 2 || (fields[1] != "device" && fields[1] != "unauthorized") || strings.HasPrefix(fields[0], "emulator-") {
			continue
		}
		p := phone{serial: fields[0], authorized: fields[1] == "device", connection: "usb"}
		if strings.Contains(p.serial, ":") || strings.Contains(p.serial, "._adb-tls-connect._tcp") {
			p.connection = "wifi"
		}
		if selected.serial == "" || p.precedes(selected) {
			selected = p
		}
	}
	return selected
}

func (p phone) precedes(other phone) bool {
	if p.authorized != other.authorized {
		return p.authorized
	}
	if p.connection != other.connection {
		return p.connection == "usb"
	}
	return p.serial < other.serial
}

func phoneState(info string) (string, bool, bool) {
	model, policy, _ := strings.Cut(info, "\n")
	foundKeyguard := false
	for line := range strings.Lines(policy) {
		line = strings.TrimSpace(line)
		if value, found := strings.CutPrefix(line, "showing="); found && foundKeyguard {
			locked, err := strconv.ParseBool(value)
			return strings.TrimSpace(model), locked, err == nil
		}
		foundKeyguard = line == "KeyguardServiceDelegate"
	}
	return "", false, false
}

func (d *Domain) adbPath() (path, sdk string, err error) {
	if d.sdk != "" {
		if adb, err := d.exec.LookPath(filepath.Join(d.sdk, "platform-tools", "adb")); err == nil {
			return adb, d.sdk, nil
		}
	}
	adb, err := d.exec.LookPath("adb")
	return adb, "", err
}

func (d *Domain) adbEnv(adb, sdk string) []string {
	env := []string{"HOME=" + d.home, "PATH=" + filepath.Dir(adb) + string(filepath.ListSeparator) + d.path}
	if sdk != "" {
		env = append(env, "ANDROID_HOME="+sdk)
	}
	return env
}
