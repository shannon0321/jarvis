package agyhost

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/launcherdiag"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Check verifies the selected executable and sign-in without creating a
// conversation. A cached model catalog is not evidence of a working profile.
func (m *Manager) Check(ctx context.Context, launch Launch) proto.LauncherCheck {
	dir, err := os.MkdirTemp("", "persona-check-")
	if err != nil {
		return proto.LauncherCheck{Error: "cannot create temporary launcher profile"}
	}
	defer os.RemoveAll(dir)
	home, err := PrepareTemporaryHome(dir, m.config.Home, m.config.Data, m.config.Config)
	if err != nil {
		return proto.LauncherCheck{Error: "cannot prepare temporary launcher profile"}
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	result := m.models(ctx, launch, dir, []string{"HOME=" + home, "PERSONA_REAL_HOME=" + m.config.Home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "ANTIGRAVITY_CLI_CONFIG_DIR=" + nativeData(home)})
	if result.Kind == launcherdiag.Login && m.HostSignedIn(ctx, launch) {
		result.Kind, result.Error = launcherdiag.Profile, "Sign-in works only outside the isolated profile"
	}
	return result
}

func (m *Manager) HostSignedIn(ctx context.Context, launch Launch) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return m.models(ctx, launch, m.config.Home, nil).OK
}

func (m *Manager) models(ctx context.Context, launch Launch, dir string, profile []string) proto.LauncherCheck {
	spec := launchSpec{Launch: launch, Home: m.config.Home}
	argv, overrides := spec.invocation(profile, "models")
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	if launch.Invocation != "" {
		osproc.SetMSYSCommandLine(cmd)
	}
	cmd.Env = identity.Environment(os.Environ(), append(overrides, "AGY_ENABLE_HUB=", "PERSONA_HOME="+m.config.NodeHome)...)
	if launch.Invocation == "" && len(launch.Args) == 0 {
		env, err := launchpolicy.Apply(m.config.NodeHome, "agy", cmd.Env)
		if err != nil {
			return proto.LauncherCheck{Error: err.Error()}
		}
		cmd.Env = env
	}
	cmd.SysProcAttr = osproc.SessionGroupAttr()
	cmd.Cancel = func() error { return osproc.StopGroup(cmd.Process.Pid, true) }
	cmd.WaitDelay = time.Second
	var output, diagnostic osproc.TailBuffer
	cmd.Stdout, cmd.Stderr = &output, &diagnostic
	err := cmd.Run()
	return modelCheck(ctx.Err(), err, output.String(), diagnostic.String())
}

func modelCheck(cancelled, err error, output, diagnostic string) proto.LauncherCheck {
	if cancelled == nil && err == nil {
		if models, e := modelcatalog.TSVModels(strings.NewReader(output)); e == nil && len(models) > 0 {
			return proto.LauncherCheck{OK: true}
		}
	}
	kind := launcherdiag.OfRun(err, cancelled != nil)
	if kind == "" && strings.Contains(diagnostic+"\n"+output, proto.TurnErrorNotLoggedIn) {
		kind = launcherdiag.Login // the CLI's own error code for a profile not signed in ("HTTP 409 not_logged_in")
	}
	// Model providers and login prompts can include secrets. Return only a
	// bounded classification, leaving the raw streams in this process.
	return proto.LauncherCheck{Kind: kind, Error: "The launcher could not list models"}
}
