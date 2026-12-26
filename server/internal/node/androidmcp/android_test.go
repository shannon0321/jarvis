package androidmcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type fakeExecutor struct {
	look   func(string) (string, error)
	output func(Command) ([]byte, error)
	start  func(Command) (io.ReadWriteCloser, error)
}

func (e fakeExecutor) LookPath(path string) (string, error) { return e.look(path) }
func (e fakeExecutor) Output(_ context.Context, cmd Command) ([]byte, error) {
	return e.output(cmd)
}
func (e fakeExecutor) Start(_ context.Context, cmd Command) (io.ReadWriteCloser, error) {
	return e.start(cmd)
}

type fakeClock struct{ timeout time.Duration }

func (c *fakeClock) WithTimeout(ctx context.Context, duration time.Duration) (context.Context, context.CancelFunc) {
	c.timeout = duration
	return context.WithCancel(ctx)
}

func TestDisabledDoesNotLookUpProbeOrStartAnything(t *testing.T) {
	clock := &fakeClock{}
	d := New(Dependencies{Home: t.TempDir(), Executor: fakeExecutor{}, Clock: clock})
	got, err := d.Handle(t.Context(), json.RawMessage(`{"enabled":false}`))
	if err != nil || got != (proto.AndroidStatus{}) || clock.timeout != 0 {
		t.Fatalf("disabled status = %+v, timeout = %s, err = %v", got, clock.timeout, err)
	}
	if _, err := os.Stat(d.cache); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disabled cache exists: %v", err)
	}
}

func TestAndroidStatusUsesOneSelectedPhoneShell(t *testing.T) {
	const header = "List of devices attached\n"
	for _, tc := range []struct {
		name, listing, shell, version, model, connection, serial string
		state                                                    proto.AndroidState
		authorized, locked                                       bool
		badADB, wantError                                        bool
	}{
		{name: "ready USB wins authorized Wi-Fi", listing: header + "192.0.2.1:5555 device product:test\nz-usb device usb:1-1\na-usb device usb:1-2\n",
			shell: "Synthetic Phone\n KeyguardServiceDelegate\n  showing=false\n", model: "Synthetic Phone", connection: "usb",
			serial: "a-usb", state: proto.AndroidReady, authorized: true},
		{name: "locked wireless wins unauthorized USB", listing: header + "test-usb unauthorized usb:1-1\nphone._adb-tls-connect._tcp device\n",
			shell: "Synthetic Phone\n KeyguardServiceDelegate\n  showing=true\n", model: "Synthetic Phone", connection: "wifi",
			serial: "phone._adb-tls-connect._tcp", state: proto.AndroidLocked, authorized: true, locked: true},
		{name: "unauthorized", listing: header + "test-phone unauthorized usb:1-1\n", connection: "usb", state: proto.AndroidUnauthorized},
		{name: "unplugged", listing: header + "emulator-5554 device\n", state: proto.AndroidUnplugged},
		{name: "missing adb", badADB: true, state: proto.AndroidMissingADB},
		{name: "missing runtime", version: "v22.11.0", state: proto.AndroidMissingRuntime},
		{name: "unknown keyguard", listing: header + "test-phone device\n",
			serial: "test-phone", shell: "Synthetic Phone\n  showing=false\n", wantError: true},
		{name: "failed listing", listing: "", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := &fakeClock{}
			var shells int
			d := New(Dependencies{Home: t.TempDir(), Clock: clock, Executor: fakeExecutor{
				look: func(name string) (string, error) {
					if filepath.IsAbs(name) || name == "adb" && tc.badADB {
						return "", os.ErrNotExist
					}
					return "/bin/" + name, nil
				},
				output: func(cmd Command) ([]byte, error) {
					switch {
					case cmd.Path == "/bin/node" && slices.Equal(cmd.Args, []string{"--version"}):
						if tc.version != "" {
							return []byte(tc.version), nil
						}
						return []byte("v22.12.0\n"), nil
					case cmd.Path == "/bin/adb" && slices.Equal(cmd.Args, []string{"devices", "-l"}):
						return []byte(tc.listing), nil
					case cmd.Path == "/bin/adb" && slices.Equal(cmd.Args, []string{"-s", tc.serial, "shell", phoneInfo}):
						shells++
						return []byte(tc.shell), nil
					default:
						t.Fatalf("unexpected command: %+v", cmd)
						return nil, nil
					}
				},
			}})
			got, err := d.Status(t.Context(), proto.AndroidStatusRequest{Enabled: true, Language: "zh-Hans"})
			if tc.wantError {
				if err == nil || got.Ready {
					t.Fatalf("uncertain observation: %+v, %v", got, err)
				}
				return
			}
			if err != nil || !got.Enabled || got.State != tc.state || got.Ready != (tc.state == proto.AndroidReady) ||
				got.Model != tc.model || got.Connection != tc.connection || clock.timeout != 4*time.Second {
				t.Fatalf("status = %+v, timeout = %s, err = %v", got, clock.timeout, err)
			}
			if (got.Authorized != nil) != (tc.connection != "") || got.Authorized != nil && *got.Authorized != tc.authorized {
				t.Fatalf("authorization = %v", got.Authorized)
			}
			if tc.authorized && (shells != 1 || got.Locked == nil || *got.Locked != tc.locked) ||
				!tc.authorized && (shells != 0 || got.Locked != nil) {
				t.Fatalf("shells = %d, lock = %v", shells, got.Locked)
			}
			if tc.state == proto.AndroidMissingADB && !strings.Contains(got.Note, "adb") ||
				tc.state == proto.AndroidMissingRuntime && !strings.Contains(got.Note, "Node.js 22.12") {
				t.Fatalf("install hint = %q", got.Note)
			}
		})
	}
}

type fakePipe struct{ io.ReadWriteCloser }

func TestPinnedInstallUsesScriptFreeCIAndRejectsCorruption(t *testing.T) {
	t.Setenv("MOBILEMCP_AUTH", "test-value")
	var installs, starts int
	var integrityFailure error
	d := New(Dependencies{Home: t.TempDir(), Clock: &fakeClock{}, Executor: fakeExecutor{
		look: func(name string) (string, error) {
			if filepath.IsAbs(name) {
				return "", os.ErrNotExist
			}
			return "/bin/" + name, nil
		},
		output: func(cmd Command) ([]byte, error) {
			if cmd.Path == "/bin/node" && slices.Equal(cmd.Args, []string{"--version"}) {
				return []byte("v22.12.0\n"), nil
			}
			if cmd.Path != "/bin/npm" || !slices.Equal(cmd.Args[:5], []string{
				"ci", "--ignore-scripts", "--no-audit", "--no-fund", "--omit=dev",
			}) {
				t.Fatalf("unlocked installer: %+v", cmd)
			}
			installs++
			info, err := os.Stat(cmd.Dir)
			if err != nil || info.Mode().Perm() != 0700 {
				t.Fatalf("installer directory: %v, %v", info, err)
			}
			lock, err := os.ReadFile(filepath.Join(cmd.Dir, "package-lock.json"))
			if err != nil || !strings.Contains(string(lock), "sha512-snfGMvfONZ6KJCuuOwvUm8KebJWD51nt4I0RIlTWt2730clA5XGNfZOstwNPDU9+o9Cqda1P8m5n9by3x0dRRg==") {
				t.Fatalf("missing approved release pin: %v", err)
			}
			main := filepath.Join(cmd.Dir, entry)
			if err := os.MkdirAll(filepath.Dir(main), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(main, []byte("synthetic entry"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(filepath.Dir(main), "dependency.js"), []byte("synthetic dependency"), 0600); err != nil {
				t.Fatal(err)
			}
			return nil, integrityFailure
		},
		start: func(cmd Command) (io.ReadWriteCloser, error) {
			starts++
			if cmd.Path != "/bin/node" || !slices.Equal(cmd.Args, []string{filepath.Join(cmd.Dir, entry), "--stdio"}) ||
				!slices.Contains(cmd.Env, "MOBILEMCP_LEGACY_ROBOT=1") || !slices.Contains(cmd.Env, "MOBILEMCP_DISABLE_TELEMETRY=1") ||
				slices.Contains(cmd.Env, "MOBILEMCP_AUTH=test-value") {
				t.Fatalf("unexpected launch: %+v", cmd)
			}
			return fakePipe{}, nil
		},
	}})
	for range 2 {
		if _, err := d.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if installs != 1 || starts != 2 {
		t.Fatalf("installs=%d, starts=%d", installs, starts)
	}
	dep := filepath.Join(d.cache, releaseDir, filepath.Dir(entry), "dependency.js")
	if err := os.WriteFile(dep, []byte("corrupted dependency"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Start(t.Context()); !errors.Is(err, errIntegrity) {
		t.Fatalf("corrupted cache was accepted: %v", err)
	}
	integrityFailure = errors.New("npm EINTEGRITY")
	if _, err := d.Start(t.Context()); !errors.Is(err, integrityFailure) || starts != 2 || installs != 2 {
		t.Fatalf("npm integrity failure was accepted: %v, installs=%d, starts=%d", err, installs, starts)
	}
	if entries, err := os.ReadDir(d.cache); err != nil || len(entries) != 0 {
		t.Fatalf("unverified files survived: %v, %v", entries, err)
	}
}
