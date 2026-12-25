package rollover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// RotateFormer prepends a replaced main conversation to list, deduplicating by SessionID
// and bounding the slice to maxEntries.
func RotateFormer[T any](list []T, entry T, maxEntries int, idOf func(T) string) []T {
	id := idOf(entry)
	out := slices.DeleteFunc(slices.Clone(list), func(f T) bool { return idOf(f) == id })
	out = append([]T{entry}, out...)
	if maxEntries > 0 && len(out) > maxEntries {
		out = out[:maxEntries]
	}
	return out
}

// MainExecSnapshot captures the latest observed execution state of the main conversation.
type MainExecSnapshot struct {
	SessionID string `json:"session_id,omitempty"`
	MachineID string `json:"machine_id,omitempty"`
	Proxy     string `json:"proxy,omitempty"`
	proto.AssistantExecution
}

// MergeMainExecution merges an observed main execution view with the previously persisted one,
// returning the merged view and whether the persisted record should be updated.
func MergeMainExecution(last, out MainExecSnapshot) (merged MainExecSnapshot, shouldSave bool) {
	same := last.SessionID == out.SessionID && last.MachineID == out.MachineID
	if out.State == proto.ExecutionOffline || out.State == proto.ExecutionStopped {
		if same && (out.Source == "" || out.Source == last.Source) &&
			(out.Harness == "" || out.Harness == last.Harness) {
			if out.Location == nil {
				out.Location = last.Location
			}
			if out.Harness == "" {
				out.Harness, out.HarnessLabel = last.Harness, last.HarnessLabel
			}
			if out.Source == "" {
				out.Source, out.Proxy = last.Source, last.Proxy
			}
		}
		return out, false
	}
	if out.State != proto.ExecutionRunning || out.Source == "" {
		return out, false
	}
	if same && last.State == out.State && last.Source == out.Source && last.Proxy == out.Proxy &&
		last.Harness == out.Harness && last.HarnessLabel == out.HarnessLabel && sameExecLocation(last.Location, out.Location) {
		return out, false
	}
	return out, true
}

func sameExecLocation(a, b *proto.ExecutionLocation) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// MainReplaceOps provides narrow callbacks for manual /main/new and /main/clear transitions.
type MainReplaceOps[P any] struct {
	CurrentMain  func(context.Context) (mainID, routeMachine string)
	FindSession  func(context.Context, string, string) (string, proto.Session, bool)
	HistoryKnown func(context.Context, string, string) bool
	FetchHandoff func(context.Context, string, string, *LegacyHandoff[P]) error
	ModelPick    func(context.Context, string, string) (P, bool)
	IsExternal   func(P) bool
	PutAway      func(context.Context, string, string, time.Time) error
	CloseMain    func(context.Context, string, proto.Session)
	ErrChanged   func(context.Context) error
	ErrBusy      func(context.Context) error
	Store        func() SeedStore
	Available    func(context.Context, string, string) error
	Logf         func(string, ...any)
}

// NewMain archives the active main conversation and optionally saves its handoff for the next one.
func NewMain[P any](ctx context.Context, book *LegacyBook[P], ops MainReplaceOps[P], carry bool, expect string, now time.Time) (string, bool, error) {
	book.Mu.Lock()
	defer book.Mu.Unlock()
	old, routeMachine := ops.CurrentMain(ctx)
	if expect != "" && expect != old {
		return "", false, ops.ErrChanged(ctx)
	}
	st := ops.Store()
	if old == "" {
		if h, _ := book.Read(ctx, st, ops.Available); h.Pick != nil {
			book.DropCarriedPick(ctx, st, h, ops.Logf)
		}
		return "", false, nil
	}
	machine, c, found := ops.FindSession(ctx, old, routeMachine)
	if found && (c.Status == proto.StatusWorking || (c.Compaction != nil && c.Compaction.State == proto.CompactionRunning)) {
		return "", false, ops.ErrBusy(ctx)
	}
	if !found {
		machine = routeMachine
	}
	now = now.UTC()
	handoff := LegacyHandoff[P]{From: old, MachineID: machine, Until: now}
	carried := false
	if carry && (found || ops.HistoryKnown(ctx, machine, old)) {
		err := ops.FetchHandoff(ctx, machine, old, &handoff)
		handoff.From, handoff.MachineID, handoff.Until = old, machine, now
		if err != nil && ops.Logf != nil {
			ops.Logf("assistant: what the main conversation left: %v", err)
		}
		carried = handoff.Summary != "" || len(handoff.Recent) > 0
	}
	if err := book.Save(ctx, st, handoff); err != nil {
		return "", false, err
	}
	if err := ops.PutAway(ctx, machine, old, now); err != nil {
		return "", false, err
	}
	if ops.Logf != nil {
		ops.Logf("assistant: main conversation %s put away (carried over: %v)", old, carried)
	}
	return old, carried, nil
}

// ClearMain clears the main conversation context in place while preserving its model pick.
func ClearMain[P any](ctx context.Context, book *LegacyBook[P], ops MainReplaceOps[P], expect string, now time.Time) (string, error) {
	ctx = context.WithoutCancel(ctx)
	old, machine, c, found, err := clearMainLocked(ctx, book, ops, expect, now)
	if err != nil || old == "" {
		return old, err
	}
	if found {
		ops.CloseMain(ctx, machine, c)
	}
	if ops.Logf != nil {
		ops.Logf("assistant: main conversation %s cleared", old)
	}
	return old, nil
}

func clearMainLocked[P any](ctx context.Context, book *LegacyBook[P], ops MainReplaceOps[P], expect string, now time.Time) (old, machine string, c proto.Session, found bool, err error) {
	book.Mu.Lock()
	defer book.Mu.Unlock()
	old, routeMachine := ops.CurrentMain(ctx)
	if expect != "" && expect != old {
		return "", "", c, false, ops.ErrChanged(ctx)
	}
	st := ops.Store()
	cleared := LegacyHandoff[P]{}
	if old == "" {
		h, readErr := book.Read(ctx, st, ops.Available)
		if readErr != nil {
			return "", "", c, false, readErr
		}
		cleared.Pick = h.Pick
		if h.Pick != nil && ops.IsExternal(*h.Pick) {
			cleared.For = h.For
		}
	} else if p, ok := ops.ModelPick(ctx, routeMachine, old); ok {
		cleared.Pick = &p
	}
	if err := book.Save(ctx, st, cleared); err != nil {
		return "", "", c, false, err
	}
	if old == "" {
		return "", "", c, false, nil
	}
	machine, c, found = ops.FindSession(ctx, old, routeMachine)
	if !found {
		machine = routeMachine
	}
	if err := ops.PutAway(ctx, machine, old, now.UTC()); err != nil {
		return "", "", c, false, err
	}
	return old, machine, c, found, nil
}

// MainRouteOps supplies narrow handlers for main conversation compact/new/clear HTTP routes.
type MainRouteOps struct {
	DefaultMachine func(context.Context) string
	HasDevice      func(context.Context, string) bool
	Compact        func(context.Context, string, string) error
	NewMain        func(ctx context.Context, carry bool, expect string) (string, bool, error)
	ClearMain      func(ctx context.Context, expect string) (string, error)
}

// RegisterMainRoutes registers the main-conversation compact, new, and clear HTTP routes.
func RegisterMainRoutes(handle func(string, http.HandlerFunc), ops MainRouteOps) {
	handle("POST /api/v1/assistant/conversations/{id}/compact", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			MachineID string `json:"machine_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		if in.MachineID == "" {
			in.MachineID = ops.DefaultMachine(r.Context())
		}
		if !ops.HasDevice(r.Context(), in.MachineID) {
			apierr.Write(w, http.StatusBadRequest, fmt.Errorf("no machine %q", in.MachineID))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
		defer cancel()
		if err := ops.Compact(ctx, in.MachineID, r.PathValue("id")); err != nil {
			apierr.Call(w, err)
			return
		}
		apierr.WriteJSON(w, map[string]any{"ok": true})
	})
	handle("POST /api/v1/assistant/main/new", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Carry  string `json:"carry"`
			Expect string `json:"expect"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		if in.Carry != "" && in.Carry != "summary" && in.Carry != "none" {
			apierr.Write(w, http.StatusBadRequest, fmt.Errorf("carry %q: summary or none", in.Carry))
			return
		}
		old, carried, err := ops.NewMain(r.Context(), in.Carry != "none", in.Expect)
		if err != nil {
			apierr.Call(w, err)
			return
		}
		apierr.WriteJSON(w, map[string]any{"ok": true, "archived": old, "carried": carried})
	})
	handle("POST /api/v1/assistant/main/clear", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Expect string `json:"expect"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		old, err := ops.ClearMain(r.Context(), in.Expect)
		if err != nil {
			apierr.Call(w, err)
			return
		}
		apierr.WriteJSON(w, map[string]any{"ok": true, "archived": old})
	})
}

// InheritExecution picks launcher/model/effort for a rollover successor from the kept pick or active row.
func InheritExecution(hasPick bool, pickLauncher, pickModel, pickEffort string, cur proto.Session) (launcher, model, effort string) {
	if hasPick && !proto.IsExternalLauncher(pickLauncher) {
		return pickLauncher, pickModel, pickEffort
	}
	if cur.Launcher != "" && !proto.IsExternalLauncher(cur.Launcher) {
		return cur.Launcher, cur.Model, cur.Effort
	}
	return "", "", ""
}
