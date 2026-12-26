package computeruse

// Installing Cua Driver and asking for its permissions from the app (computer.install, computer.grant, computer.cancel;
// docs/extensions/computer-use.md "One-tap installation"): one background job at a time, whose state comes back with computer.status.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// cuaInstallBase is where Cua publishes its installer (tests point it elsewhere). install.sh hands over to
// _install-rust.sh, which sources _install-common.sh: all three are fetched first and run from disk, so nothing else
// is fetched as code while it runs (the release archive is, and the installer checks it against the release's
// SHA256SUMS).
const cuaScriptMost = 2 << 20

// jobSlot is one background job at a time (an install, a grant…): the running one, or the last. Cua Driver and ego
// lite each have their own (cuaJob, egoJob).
type jobSlot struct {
	mu     sync.Mutex
	job    *proto.ComputerJob
	cancel context.CancelFunc
	now    func() time.Time
}

func (s *jobSlot) current() *proto.ComputerJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job == nil {
		return nil
	}
	j := *s.job
	return &j
}

// start runs run in the background as the slot's job of kind; one at a time. then, when set, runs after a success.
func jobLimit(kind string) time.Duration {
	switch kind {
	case "install":
		return 15 * time.Minute
	case "grant":
		return 10 * time.Minute
	default:
		return time.Minute
	}
}

func jobBusy(kind string) error {
	switch kind {
	case "install":
		return i18n.Err("hub-computer.rpc_busy_install")
	case "grant":
		return i18n.Err("hub-computer.rpc_busy_grant")
	default:
		return i18n.Err("hub-computer.rpc_busy_open")
	}
}

func (s *jobSlot) start(kind string, run func(ctx context.Context, step func(string)) error, then func()) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.job; j != nil && j.State == "running" {
		return jobBusy(j.Kind)
	}
	ctx, cancel := context.WithTimeout(context.Background(), jobLimit(kind))
	job := &proto.ComputerJob{Kind: kind, State: "running", Started: s.now().UTC()}
	s.job, s.cancel = job, cancel
	go func() {
		defer cancel()
		err := run(ctx, func(step string) {
			s.mu.Lock()
			job.Step = step
			s.mu.Unlock()
		})
		s.mu.Lock()
		switch {
		case errors.Is(ctx.Err(), context.Canceled):
			job.State, job.Step = "cancelled", ""
		case err != nil:
			job.State, job.Error = "failed", err.Error()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				job.Error = i18n.T(i18n.Default, "hub-computer.rpc_timeout", i18n.Args{"duration": jobLimit(kind).String()})
			}
		default:
			job.State, job.Step = "done", ""
		}
		s.mu.Unlock()
		if job.State == "done" && then != nil {
			then()
		}
	}()
	return nil
}

// cancelInstall stops a running install (a grant or an open waits on the Mac's own windows: closing those is the
// user's).
func (s *jobSlot) cancelInstall() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.job; j == nil || j.State != "running" || j.Kind != "install" {
		return false
	}
	s.cancel()
	return true
}

func (d *Service) currentJob() *proto.ComputerJob { return d.cuaJob.current() }

// startJob runs a Cua Driver job; an install that worked asks for the permissions straight away.
func (d *Service) startJob(kind string, run func(ctx context.Context, step func(string)) error) error {
	var then func()
	if kind == "install" {
		then = func() { _ = d.startJob("grant", d.grantCua) }
	}
	return d.cuaJob.start(kind, run, then)
}

func (d *Service) cancelJob() bool { return d.cuaJob.cancelInstall() }

// installCua downloads Cua's installer, checks it, and runs it: into /Applications and ~/.local/bin, the shell's rc
// files left alone, with its usage statistics off (also for the install itself).
func (d *Service) installCua(ctx context.Context, step func(string)) error {
	if d.installOS != "darwin" {
		return i18n.Err("hub-computer.rpc_mac_only")
	}
	if d.cuaBin() != "" {
		return i18n.Err("hub-computer.rpc_installed")
	}
	step(i18n.T(i18n.Default, "hub-computer.rpc_download_installer"))
	dir, err := os.MkdirTemp("", "persona-cua-install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for _, name := range [...]string{"install.sh", "_install-rust.sh", "_install-common.sh"} {
		data, err := fetchScript(ctx, d.cuaInstallBase+name)
		if err != nil {
			return fmt.Errorf("%s%w", i18n.T(i18n.Default, "hub-computer.rpc_download_file", i18n.Args{"name": name, "detail": ""}), err)
		}
		if err := checkScript(name, data); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o700); err != nil {
			return err
		}
	}
	step(i18n.T(i18n.Default, "hub-computer.rpc_install_cua"))
	args := []string{filepath.Join(dir, "install.sh"), "--no-modify-path"}
	if _, err := exec.LookPath("cosign"); err == nil {
		args = append(args, "--require-signature") // the release's Sigstore bundle too
	}
	cmd := exec.CommandContext(ctx, "/bin/bash", args...)
	cmd.Dir = dir
	cmd.Env = append(d.environment(), "CUA_DRIVER_RS_TELEMETRY_ENABLED=0", "CUA_DRIVER_NO_MODIFY_PATH=1")
	d.killGroupOnCancel(cmd)
	var out osproc.TailBuffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return i18n.Err("hub-computer.rpc_installer_failed", i18n.Args{"reason": i18n.Verbatim(err.Error()), "detail": oneLine(out.String(), 4)})
	}
	bin := d.cuaBin()
	if bin == "" {
		return i18n.Err("hub-computer.rpc_cua_not_found", i18n.Args{"detail": oneLine(out.String(), 2)})
	}
	step(i18n.T(i18n.Default, "hub-computer.rpc_telemetry_step"))
	if o, err := cuaRun(ctx, bin, "telemetry", "disable"); err != nil {
		return i18n.Err("hub-computer.rpc_telemetry_failed", i18n.Args{"detail": textfmt.CompactFirstLine(o)})
	}
	return nil
}

// checkScript: what is fetched is Cua's installer, as far as can be told before running it. The two it runs are bash
// scripts, the one they source a shell file, and the one that downloads the release still checks it against the
// release's SHA256SUMS.
func checkScript(name string, data []byte) error {
	bash := bytes.HasPrefix(data, []byte("#!/bin/bash")) || bytes.HasPrefix(data, []byte("#!/usr/bin/env bash"))
	if name == "_install-common.sh" {
		bash = bytes.HasPrefix(data, []byte("#")) && !bytes.HasPrefix(bytes.TrimSpace(data), []byte("<"))
	}
	if !bash {
		return i18n.Err("hub-computer.rpc_bad_cua_script", i18n.Args{"name": name})
	}
	if name == "_install-rust.sh" && !bytes.Contains(data, []byte("SHA256SUMS")) {
		return i18n.Err("hub-computer.rpc_missing_sha")
	}
	return nil
}

// grantCua asks macOS for Cua Driver's two permissions: `cua-driver permissions grant` opens CuaDriver.app, whose
// dialogs are answered on the Mac's own screen (or over its live screen, #1184).
func (d *Service) grantCua(ctx context.Context, step func(string)) error {
	bin := d.cuaBin()
	if bin == "" {
		return i18n.Err("hub-computer.rpc_missing_cua")
	}
	step(i18n.T(i18n.Default, "hub-computer.rpc_wait_permission"))
	out, err := exec.CommandContext(ctx, bin, "permissions", "grant").CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return i18n.Err("hub-computer.rpc_grant_failed", i18n.Args{"detail": textfmt.CompactFirstLine(strings.TrimSpace(string(out)))})
	}
	return nil
}

func fetchScript(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, cuaScriptMost+1))
	if err != nil {
		return nil, err
	}
	if len(data) > cuaScriptMost {
		return nil, i18n.Err("hub-computer.rpc_download_large")
	}
	return data, nil
}

// oneLine is the last n lines of a process's output on one line, for the app.
func oneLine(out string, n int) string {
	return strings.ReplaceAll(textfmt.LastLines(strings.TrimSpace(out), n), "\n", " / ")
}
