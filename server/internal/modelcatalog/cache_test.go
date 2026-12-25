package modelcatalog

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func exampleCatalog(model string) proto.LauncherModels {
	return proto.LauncherModels{Agent: "test", Models: []proto.AgentModel{
		{ID: "alias", Name: "Model 5.5", Resolved: model},
	}}
}

func TestCatalogProbeOutlivesCancellationAndPersistsOnce(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		cache := NewCache(dir, time.Now, t.Logf)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		started := make(chan struct{})
		probe := func(ctx context.Context, _ bool) (proto.LauncherModels, error) {
			close(started)
			time.Sleep(14 * time.Second)
			return exampleCatalog("engine-5-5"), ctx.Err()
		}
		first := make(chan error, 1)
		go func() {
			_, err := cache.Read(ctx, "launcher", "rev", false, ProbeTimeout, probe)
			first <- err
		}()
		<-started
		if err := <-first; !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("first caller: %v", err)
		}
		noProbe := func(context.Context, bool) (proto.LauncherModels, error) {
			t.Error("started a duplicate probe")
			return proto.LauncherModels{}, errors.New("duplicate probe")
		}
		got, err := cache.Read(t.Context(), "launcher", "rev", true, ProbeTimeout, noProbe)
		if err != nil || len(got.Models) == 0 || got.Models[0].Resolved != "engine-5-5" {
			t.Fatalf("coalesced reply: %+v, %v", got, err)
		}
		restored := NewCache(dir, time.Now, t.Logf)
		got, err = restored.Read(t.Context(), "launcher", "rev", false, ProbeTimeout, noProbe)
		if err != nil || len(got.Models) == 0 || got.Models[0].Resolved != "engine-5-5" {
			t.Fatalf("restored catalog: %+v, %v", got, err)
		}
		info, err := os.Stat(cache.path("launcher"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("cache file mode: %v", info.Mode().Perm())
		}
	})
}

func TestStaleCatalogRevalidatesWithoutBlocking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := NewCache("", time.Now, t.Logf)
		var attempts atomic.Int32
		probe := func(ctx context.Context, refresh bool) (proto.LauncherModels, error) {
			switch attempts.Add(1) {
			case 1:
				return exampleCatalog("first"), nil
			case 2:
				if !refresh {
					t.Error("stale read did not request a refresh")
				}
				time.Sleep(8 * time.Second)
				return proto.LauncherModels{}, errors.New("temporarily unavailable")
			default:
				return exampleCatalog("new"), ctx.Err()
			}
		}
		read := func(refresh bool, want string) {
			t.Helper()
			got, err := cache.Read(t.Context(), "launcher", "rev", refresh, ProbeTimeout, probe)
			if err != nil || len(got.Models) != 1 || got.Models[0].Resolved != want {
				t.Fatalf("read catalog: %+v, %v want %s", got, err, want)
			}
		}
		read(false, "first")
		time.Sleep(catalogFreshFor)
		read(false, "first")
		read(false, "first")
		time.Sleep(9 * time.Second)
		read(false, "first")
		if got := attempts.Load(); got != 2 {
			t.Fatalf("refresh attempts before backoff: %d", got)
		}
		read(true, "new")
		read(false, "new")
	})
}

func TestWarmSweepsPerMachineAndExplicitRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewCache("", time.Now, t.Logf)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		sweeps, reads := 0, 0
		probe := func(context.Context, bool) (proto.LauncherModels, error) { reads++; return exampleCatalog("test"), nil }
		refresh := func(ctx context.Context) {
			sweeps++
			for range 3 {
				if _, err := c.Read(ctx, "k", "r", false, ProbeTimeout, probe); err != nil {
					t.Error(err)
				}
			}
			<-ctx.Done()
		}
		for range 2 {
			go c.Warm(ctx, "same", refresh)
		}
		time.Sleep(20 * time.Second)
		synctest.Wait()
		if sweeps != 1 || reads != 1 {
			t.Fatalf("sweeps %d reads %d", sweeps, reads)
		}
		if _, err := c.Read(ctx, "k", "r", true, ProbeTimeout, probe); err != nil || reads != 2 {
			t.Fatal("explicit refresh did not probe")
		}
	})
}

// The last list stands while its source has no answer, however old it is: a launcher would have no default model without
// it. Whoever asks for a fresh one hears why there is none.
func TestTheLastCatalogStandsWhileNobodyAnswers(t *testing.T) {
	now, failed := time.Now(), error(nil)
	cache := NewCache("", func() time.Time { return now }, t.Logf)
	read := func(refresh bool) (proto.LauncherModels, error) {
		return cache.Read(t.Context(), "launcher", "revision", refresh, time.Minute, func(context.Context, bool) (proto.LauncherModels, error) {
			if failed != nil {
				return proto.LauncherModels{}, failed
			}
			return proto.LauncherModels{Models: []proto.AgentModel{{ID: "example", Default: true}}}, nil
		})
	}
	if _, err := read(false); err != nil {
		t.Fatal(err)
	}
	now, failed = now.Add(3*catalogKeepFor), errors.New("no session has opened yet")
	if got, err := read(false); err != nil || len(got.Models) != 1 || got.Models[0].ID != "example" {
		t.Errorf("three days later, with no answer: %+v, %v", got, err)
	}
	if _, err := read(true); !errors.Is(err, failed) {
		t.Errorf("a refresh says %v, want why there is no list", err)
	}
}
