package hub

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/shannon0321/jarvis/server/internal/dbpath"
	"github.com/shannon0321/jarvis/server/internal/hub/overlap"
	"github.com/shannon0321/jarvis/server/internal/hubedge"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/operations/storagecutover"
	"github.com/shannon0321/jarvis/server/internal/procs"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// The hub's edge (internal/hubedge): `personad hub run` holds the ports and runs the
// hub as a slot behind them (`personad hub slot`), so an update or a deploy starts the new binary next to the one
// serving and switches only once it is up. Without the edge (Windows, Docker, PERSONA_HUB_EDGE=0) the hub serves by
// itself, as before.

// EnvEdge set to 0 runs the hub without its edge.
const EnvEdge = "PERSONA_HUB_EDGE"

// maxSocketPath keeps the slots' socket paths under every system's limit for a Unix socket address (macOS: 104).
const maxSocketPath = 100

// ControlPath is the edge's control socket (`personad hub switch`).
func ControlPath() string { return filepath.Join(edgeRunDir(), "hub-edge.sock") }

func edgeRunDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(identity.DataDir(home), "run")
}

// edgeOff says why this hub serves without its edge, or "" when it runs behind one.
func edgeOff(b update.Build) string {
	switch {
	case runtime.GOOS != "linux" && runtime.GOOS != "darwin":
		return "the edge runs on Linux and macOS"
	case b.Channel == update.Docker:
		return "a Docker hub is updated by its image"
	case identity.Getenv(EnvEdge) == "0":
		return EnvEdge + "=0"
	}
	if p := filepath.Join(edgeRunDir(), "slot-a-65535.sock"); len(p) > maxSocketPath {
		return "the data directory's path is too long for its sockets (" + p + ")"
	}
	return ""
}

// Serve is `personad hub run`: the hub behind its edge, or by itself where the edge does not run.
func Serve(ctx context.Context, b update.Build) error {
	claimInherited() // before anything can start a process (listen.go)
	procs.AtStart()  // at most procs.Max Ps here (the edge, or a hub serving by itself), and the cap for its children
	logger := log.New(os.Stderr, "", log.LstdFlags)
	if why := edgeOff(b); why != "" {
		if identity.Getenv(EnvEdge) != "" || runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
			logger.Printf("hub: serving without the edge: %s", why)
		}
		return Run(ctx, b)
	}
	cfg, err := LoadConfig()
	if err != nil {
		return err
	}
	binary, err := runningBinary()
	if err != nil {
		return err
	}
	addrs := []string{cfg.Listen}
	if cfg.Public.TLSListen != "" {
		addrs = append(addrs, cfg.Public.TLSListen)
	}
	var lns []net.Listener
	for i, a := range addrs {
		ln, activated, err := listenTCP(a)
		if err != nil && i > 0 && tlsAddressGone(a, err) {
			// The TLS address is not this machine's now (DHCP moved it): serve without it, as the hub does by itself
			// (public.go startPublic); the slot finds no socket for it and turns TLS off.
			logger.Printf("hub edge: %s is not an address of this machine now: no TLS port", a)
			continue
		}
		if err != nil {
			for _, l := range lns {
				_ = l.Close()
			}
			return err
		}
		if activated {
			logger.Printf("hub edge: %s is the socket systemd passed", ln.Addr())
		}
		lns = append(lns, ln)
	}
	logUnclaimedInherited(logger.Printf)
	return hubedge.Run(ctx, hubedge.Options{
		Listeners: lns, Binary: binary, Args: []string{"hub", "slot"},
		RunDir: edgeRunDir(), Control: ControlPath(), Version: b.Version, Logf: logger.Printf,
		RestoreUpdate: restoreUpdate, Strict: identity.Getenv(overlap.Env) == "0",
	})
}

// restoreUpdate is the edge's way back from an update whose new slot failed (hubedge.Options.RestoreUpdate): the
// pending marker's binaries go back, the rollback is written down for the old version to record (history, bad build:
// selfupdate.go recordRolledBack), and the program the hub ran as runs again (Pending.RunPath: persona-hub for a hub
// that ran as persona-hub; an edge older than Pending.Run goes back to personad, which serves the same hub).
func restoreUpdate(build int64, cause error) (string, bool, error) {
	return restoreUpdateIn(update.Dir(), build, cause)
}

func restoreUpdateIn(dir string, build int64, cause error) (string, bool, error) {
	var p update.Pending
	ok, err := update.Load(update.PendingPath(dir), &p)
	if err != nil {
		return "", false, err
	}
	if !ok || (build != 0 && p.ToBuild != build) {
		return "", false, nil
	}
	if err := update.RestoreAll(p); err != nil {
		log.Printf("hub edge: restore %s: %v", p.Prev, err)
		return "", false, err
	}
	l := i18n.Default
	reason := i18n.T(l, "hub-selfupdate.reason_not_confirmed")
	if cause != nil {
		reason = i18n.T(l, "hub-selfupdate.reason_no_takeover", i18n.Args{"error": cause.Error()})
	}
	if err := update.Save(update.RolledBackPath(dir), update.RolledBack{FromVersion: p.FromVersion, ToVersion: p.ToVersion,
		ToBuild: p.ToBuild, Started: p.Started, At: time.Now(), Reason: reason, Auto: p.Auto, Development: p.Development, Backup: p.Backup}); err != nil {
		log.Printf("hub edge: save rollback marker: %v", err)
		return "", false, err
	}
	if err := os.Remove(update.PendingPath(dir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	update.ClearDevelopmentAdoption(dir, p)
	return p.RunPath(), true, nil
}

// RunSlot is `personad hub slot`: the hub as the edge started it. A standby checks itself (its config, the database)
// and waits; once activated, or started active, it serves on the edge's sockets until the edge releases it.
func RunSlot(ctx context.Context, b update.Build) error {
	claimInherited() // before anything can start a process (listen.go); the edge's pipes stay readable here
	procs.AtStart()  // the edge's cap, out of the environment before the slot starts anything
	slot, err := hubedge.FromEnv()
	if err != nil {
		return err
	}
	if slot == nil {
		return errors.New("hub slot: only the hub's edge starts slots (personad hub run)")
	}
	slot.Hello(b.Version, b.Number)
	logger := slotLogger(slot)
	// An update that keeps failing goes back before anything else can fail, the config included (selfupdate.go).
	fail := func(err error) error {
		slot.Failed(err.Error())
		return err
	}
	updating, err := newUpdater(&Hub{build: b, version: b.Version, logger: logger, slot: slot}).boot()
	if err != nil {
		return fail(fmt.Errorf("update recovery: %w", err))
	}
	cfg, err := LoadConfig()
	if err != nil {
		return fail(err)
	}
	plan, err := storagecutover.Load(cfg.dir, b.Commit)
	if err != nil {
		return fail(err)
	}
	if plan != nil && updating {
		return fail(errors.New("SQLite cutover requires the explicit deployment switch"))
	}
	if slot.Standby {
		cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		unchanged := false // no migration to apply: the serving slot may drain beside this one (never across a cutover)
		if plan != nil {
			target := filepath.Dir(dbpath.Path(cfg.dir, cfg.DatabaseDir, dbpath.Hub))
			err = plan.ValidateStandby(cctx, target)
		} else {
			var path string
			if path, err = cfg.databasePath(); err == nil {
				unchanged, err = overlap.Check(cctx, path)
			}
		}
		cancel()
		if err != nil {
			return fail(fmt.Errorf("database: %w", err))
		}
		if err := slot.StandbyReady(ctx, unchanged); err != nil {
			if errors.Is(err, hubedge.ErrReleased) {
				return nil // not wanted after all
			}
			return err
		}
		if plan != nil {
			output, err := plan.Import(ctx)
			if len(output) != 0 {
				logger.Printf("SQLite cutover: %s", output)
			}
			if err != nil {
				return fail(err)
			}
			defer slot.ClosePrepared()
			if err := slot.PrepareListeners(cfg.Listen, cfg.Public.TLSListen); err != nil {
				return fail(err)
			}
			slot.Ready()
			if err := slot.AwaitActive(ctx, ControlPath(), b.Number); err != nil {
				return fail(err)
			}
			if err := plan.MarkAuthoritative(); err != nil {
				return fail(err)
			}
		}
	}
	if plan != nil {
		if err := plan.RequireAuthoritative(); err != nil {
			return fail(err)
		}
	}
	// The edge's release is the planned stop, like SIGTERM (restart.go beginStop).
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-slot.Released():
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := runConfigured(ctx, b, cfg, updating, slot); err != nil {
		return fail(err)
	}
	return nil
}

// slotLogger prefixes a slot's lines with its name: two slots write to the same journal while they hand over.
func slotLogger(slot *hubedge.Slot) *log.Logger {
	prefix := ""
	if slot != nil {
		prefix = "[slot " + slot.Name + "] "
	}
	return log.New(os.Stderr, prefix, log.LstdFlags)
}
