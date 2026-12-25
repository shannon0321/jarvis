package assistant

import (
	"context"
	"errors"
	"maps"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/nativearchive"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Persona's reversible archive is authoritative. Replay its latest wish to the
// owning tool on new inventories, including automatic restores after activity.
const agentNativeArchivesKey = "sessions.archived.native"

// Node methods (node archive.go).
const (
	deviceSessionArchive   = "session.archive"   // {session_id} → {native: done|unsupported, already?, via?, reason?}
	deviceSessionUnarchive = "session.unarchive" // the same
)

const (
	nativeArchiveDone        = nativearchive.Done
	nativeArchivePending     = nativearchive.Pending
	nativeArchiveUnsupported = nativearchive.Unsupported
)

var (
	// nativeArchiveCallTimeout bounds one node call (the node's own bound on a Codex command is 30 s).
	nativeArchiveCallTimeout = 40 * time.Second
	// nativeArchiveAwait is how long an archive request waits for the tool before it answers "pending".
	nativeArchiveAwait = 8 * time.Second
	// nativeArchiveRetry is the first wait before a pending one is tried again; it doubles up to nativeArchiveRetryMost.
	nativeArchiveRetry     = time.Minute
	nativeArchiveRetryMost = 30 * time.Minute
)

type agentNativeArchive = nativearchive.Record

type agentNativeBook struct {
	queue     nativearchive.Queue
	inventory map[string]nativearchive.Inventory
	saveMu    sync.Mutex
	mu        sync.Mutex
	loaded    bool
	records   map[string]agentNativeArchive
	// intents are archives / restores asked for before the records are read (they win over what was read).
	intents map[string]agentNativeArchive
	running map[string]chan struct{} // session key → closed when its worker ends
	wishes  uint64
}

// nativeArchiveWanted asks the tool that owns s for archived (Persona's archive just changed): in the background, at
// once. Called once Persona's own state is saved (noteAgentArchive).
func (svc *Service) nativeArchiveWanted(s proto.Session, archived bool) {
	b := &svc.agentNative
	b.mu.Lock()
	svc.nativeArchiveWantedLocked(runtimeListID(s.MachineID, s.SessionID), s, archived)
	b.mu.Unlock()
}

func (svc *Service) nativeArchiveWantedLocked(key string, s proto.Session, archived bool) {
	rec := agentNativeArchive{MachineID: s.MachineID, SessionID: s.SessionID, Archived: archived, State: nativeArchivePending}
	b := &svc.agentNative
	b.wishes++
	rec.Wish = b.wishes
	if b.loaded {
		b.records = maps.Clone(b.records)
		b.records[key] = rec
	} else {
		if b.intents == nil {
			b.intents = map[string]agentNativeArchive{}
		}
		b.intents[key] = rec
	}
	svc.nativeArchiveKick(s.MachineID, key)
}

// nativeArchiveAwaited waits a little for the tool (at most nativeArchiveAwait, within ctx) for the archive request's
// answer; nil when nothing was asked.
func (svc *Service) nativeArchiveAwaited(ctx context.Context, machine, session string) *proto.NativeArchive {
	key := runtimeListID(machine, session)
	b := &svc.agentNative
	b.mu.Lock()
	done := b.running[key]
	b.mu.Unlock()
	if done != nil {
		t := time.NewTimer(nativeArchiveAwait)
		select {
		case <-done:
		case <-t.C:
		case <-ctx.Done():
		}
		t.Stop()
	}
	return svc.nativeArchiveView(machine, session)
}

// nativeArchiveView is what the archived list shows of the tool's archive; nil when it was never asked.
func (svc *Service) nativeArchiveView(machine, session string) *proto.NativeArchive {
	key := runtimeListID(machine, session)
	b := &svc.agentNative
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.intents[key]
	if !ok {
		rec, ok = b.records[key]
	}
	if !ok {
		return nil
	}
	return rec.View()
}

// Called with the book locked so enqueuing a wish and publishing its waiter
// are atomic even if all four workers are occupied.
func (svc *Service) nativeArchiveKick(machine, key string) {
	b := &svc.agentNative
	if b.running == nil {
		b.running = map[string]chan struct{}{}
		b.queue = nativearchive.New()
	}
	if b.running[key] != nil {
		return
	}
	b.running[key] = make(chan struct{})
	if b.queue.Admit(machine, key) {
		go svc.nativeArchiveRun(machine, key)
	}
}

func (svc *Service) nativeArchiveRun(machine, key string) {
	b := &svc.agentNative
	for key != "" {
		ctx, cancel := context.WithTimeout(context.Background(), nativeArchiveCallTimeout)
		svc.nativeArchiveOnce(ctx, key)
		cancel()
		b.mu.Lock()
		// A newer wish shares this waiter, including at the end of an RPC.
		if r := b.records[key]; r.State != nativeArchivePending || !r.At.IsZero() {
			close(b.running[key])
			delete(b.running, key)
			key = b.queue.Next(machine)
		}
		b.mu.Unlock()
	}
}

// nativeArchiveOnce updates only the wish it observed before the call.
func (svc *Service) nativeArchiveOnce(ctx context.Context, key string) {
	if err := svc.loadNativeArchives(ctx); err != nil {
		svc.logf("native archive: %v", err)
		return
	}
	b := &svc.agentNative
	b.mu.Lock()
	rec := b.records[key]
	owner := b.inventory[rec.MachineID].Owner(rec.SessionID)
	b.mu.Unlock()
	method := deviceSessionUnarchive
	if rec.Archived {
		method = deviceSessionArchive
	}
	var res nativearchive.Answer
	err := svc.nodeCall(ctx, rec.MachineID, method, map[string]any{"session_id": rec.SessionID}, &res)
	next := rec.Result(time.Now(), owner, method, res, err)
	b.mu.Lock()
	if b.records[key].Wish != rec.Wish {
		b.mu.Unlock()
		return
	}
	records := maps.Clone(b.records)
	records[key] = next
	b.records = records
	b.mu.Unlock()
	if err := svc.saveNativeArchives(ctx); err != nil {
		svc.logf("save native archive: %v", err)
	}
	if next.State == nativeArchivePending && next.Blocked == nil {
		svc.logf("native archive %s/%s (%s): %s; tried again later", rec.MachineID, rec.SessionID, method, next.Error)
	}
}

func (svc *Service) loadNativeArchives(ctx context.Context) error {
	b := &svc.agentNative
	b.mu.Lock()
	loaded := b.loaded
	b.mu.Unlock()
	if loaded {
		return nil
	}
	store := svc.archiveStore()
	if store == nil {
		return errors.New("no database")
	}
	records := map[string]agentNativeArchive{}
	if _, err := store.Setting(ctx, agentNativeArchivesKey, &records); err != nil {
		return err
	}
	if records == nil {
		records = map[string]agentNativeArchive{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.loaded {
		return nil
	}
	maps.Copy(records, b.intents)
	b.records, b.intents, b.loaded = records, nil, true
	return nil
}

// saveNativeArchives writes the records as they are now (a later write carries any change made meanwhile).
func (svc *Service) saveNativeArchives(ctx context.Context) error {
	store := svc.archiveStore()
	if store == nil {
		return errors.New("no database")
	}
	b := &svc.agentNative
	b.saveMu.Lock()
	defer b.saveMu.Unlock()
	b.mu.Lock()
	records := b.records
	b.mu.Unlock()
	return store.PutSetting(ctx, agentNativeArchivesKey, records)
}

// nativeArchivesListed follows machine's new session list: Persona's archive changed on its own (new activity
// restored a session) or a pending one is due again. Background; nothing when there is nothing to do.
func (svc *Service) nativeArchivesListed(d DeviceSessions) {
	machine := d.MachineID
	b := &svc.agentNative
	var version string
	if svc.devs != nil {
		if m, _, _ := svc.devs.MachineResources(machine); m != nil {
			version = m.NodeVersion
		}
	}
	inv := nativearchive.Observe(d.Connected, version, d.Sessions)
	persona := svc.agentArchives.snapshot.Load()
	now := time.Now()
	b.mu.Lock()
	if b.inventory == nil {
		b.inventory = make(map[string]nativearchive.Inventory)
	}
	b.inventory[machine] = inv
	for key, rec := range b.intents {
		if rec.MachineID == machine {
			svc.nativeArchiveKick(machine, key)
		}
	}
	records := b.records
	for key, rec := range records {
		if rec.MachineID != machine {
			continue
		}
		if persona != nil {
			if p, ok := (*persona)[key]; ok && p.Archived != rec.Archived {
				svc.nativeArchiveWantedLocked(key, p.Session, p.Archived)
				continue
			}
		}
		if rec.Due(now, inv.Owner(rec.SessionID), nativeArchiveRetry, nativeArchiveRetryMost) {
			svc.nativeArchiveKick(machine, key)
		}
	}
	b.mu.Unlock()
}
