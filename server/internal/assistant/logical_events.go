package assistant

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/history"
	"github.com/shannon0321/jarvis/server/internal/assistant/supervision"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Physical notifications remain synchronization hints. Only an authoritative pull
// may change a source generation; a delayed notification cannot roll it back.
func (s *Service) NodeEvent(machine, event string, raw json.RawMessage) bool {
	if event == "session.echo" {
		var receipt struct {
			ClientMsgID string `json:"client_msg_id"`
		}
		if json.Unmarshal(raw, &receipt) == nil && strings.HasPrefix(receipt.ClientMsgID, proto.A2ADeliveryPrefix) {
			return true // The Hub hands this receipt back to the physical node.
		}
	}
	var sid string
	var revisions struct {
		Revs map[string]int64 `json:"revs"`
	}
	switch event {
	case DeviceSessionItems:
		var header struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(raw, &header) == nil && header.SessionID != "" {
			sid = header.SessionID
			s.historySignal(machine, sid)
		}
	case "sessions.revs":
		if json.Unmarshal(raw, &revisions) != nil {
			return false
		}
		s.historySignal(machine, slices.Collect(maps.Keys(revisions.Revs))...)
	}
	st, ok := s.store().(logicalConversationStore)
	if !ok {
		return s.nodeEvent(machine, event, raw)
	}
	if event == "interaction.cancel" || event == "interaction.dismiss" {
		var p struct {
			ID        string `json:"id"`
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(raw, &p) != nil {
			return false
		}
		if routes, ok := s.store().(logicalInteractionStore); ok {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			route, err := routes.ConversationInteraction(ctx, p.ID)
			if err != nil {
				return false
			}
			if route != nil {
				if !s.physicalSameMachine(machine, route.PhysicalMachine) || p.SessionID != "" && p.SessionID != route.PhysicalSession {
					return false
				}
				_ = st.WithConversationEpoch(ctx, route.MachineID, route.SessionID, route.Epoch, func(c *managerstore.LogicalConversation) error {
					a, ok := c.Active()
					if !ok || !s.physicalSameMachine(a.MachineID, route.PhysicalMachine) || a.SessionID != route.PhysicalSession {
						return managerstore.ErrConversationEpoch
					}
					s.nodeEvent(route.MachineID, event, raw)
					return nil
				})
				return false
			}
		}
	}
	if event == "sessions.changed" {
		if s.devs == nil {
			return s.nodeEvent(machine, event, raw)
		}
		s.logicalChanged()
		rows, index, err := s.logicalIndex()
		if err != nil {
			return false
		}
		roots := map[string]bool{machine: true}
		for _, c := range rows {
			for _, seg := range c.Segments {
				if s.physicalSameMachine(seg.MachineID, machine) {
					roots[c.MachineID] = true
				}
			}
		}
		for root := range roots {
			if list, known := s.devs.Sessions(root); known {
				// Tracked runtimes deliver turn ends in their inventory instead
				// of a live event. Wake the dispatcher without settling any input.
				for i := range list {
					row := &list[i]
					if turns := row.TurnReceipts(); turns != nil && turns.Foreground != 0 && len(turns.Pending) > 0 && index[[2]string{root, row.SessionID}] != nil {
						s.logical.wake(root, row.SessionID)
					}
				}
				s.setSessions(root, list)
			}
		}
		s.historyWake()
		return false
	}
	if event == "sessions.revs" {
		// Do not block a node's reader on a write lock held by an in-flight RPC.
		s.inOrder(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			byMachine := map[string]map[string]int64{}
			for sid, rev := range revisions.Revs {
				c, err := s.physicalLogicalConversation(ctx, st, machine, sid)
				if err != nil {
					continue
				}
				root, id, value := machine, sid, rev
				if c != nil {
					a, found := c.Active()
					if !found || !s.physicalSameMachine(a.MachineID, machine) || a.SessionID != sid {
						continue
					}
					if st.ObserveConversationRevision(ctx, a.MachineID, a.SessionID, rev) != nil {
						continue
					}
					c, err = s.physicalLogicalConversation(ctx, st, machine, sid)
					if err != nil || c == nil {
						continue
					}
					root, id, value = c.MachineID, c.SessionID, c.Revision
				}
				if byMachine[root] == nil {
					byMachine[root] = map[string]int64{}
				}
				byMachine[root][id] = value
			}
			s.logicalChanged()
			for root, revs := range byMachine {
				s.logicalEmit(root, event, map[string]any{"revs": revs})
			}
		})
		return false
	}
	var p history.LiveEvent
	if event != DeviceSessionItems {
		if json.Unmarshal(raw, &p) != nil {
			switch event {
			case proto.EventTurnStarted, proto.EventTurnEnded, "session.delta":
				return false // A malformed anchor cannot bypass the logical route.
			}
			return s.nodeEvent(machine, event, raw)
		}
		sid = p.SessionID
	}
	if sid == "" {
		return s.nodeEvent(machine, event, raw)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := s.physicalLogicalConversation(ctx, st, machine, sid)
	if err != nil {
		return false
	}
	deltaChanged := event == "session.delta" && p.ProjectDelta()
	if c == nil {
		if deltaChanged {
			s.logicalEmit(machine, event, p)
			return false
		}
		var page history.NativePage
		if event == DeviceSessionItems && json.Unmarshal(raw, &page) == nil && page.Project(ctx, s.receipts(machine, sid)) {
			s.logicalEmit(machine, event, page)
			return false
		}
		return s.nodeEvent(machine, event, raw)
	}
	a, found := c.Active()
	if c.Deleted || !found || !s.physicalSameMachine(a.MachineID, machine) || a.SessionID != sid {
		return false
	}
	switch event {
	case proto.EventTurnStarted, proto.EventTurnEnded, "session.delta":
		if !p.ProjectAnchor(a) {
			return false
		}
	case DeviceSessionItems:
		var page history.LivePage
		if json.Unmarshal(raw, &page) != nil {
			return false
		}
		if page.History != "" && a.SourceHistory != "" && page.History != a.SourceHistory {
			s.historyWake()
			return false
		}
		if page.ProjectLive(a, c.MachineID, c.SessionID, c.History) != nil {
			return false
		}
		s.receipts(c.MachineID, c.SessionID).Attach(ctx, page.Items)
		s.logicalEmit(c.MachineID, event, page)
		return false
	}
	if event == proto.EventTurnEnded {
		s.logical.wake(c.MachineID, c.SessionID)
	}
	// A presentation echo can come from a text match. For a native grant,
	// use events only to wake the original receipt lookup.
	if event == proto.EventTurnStarted || event == "session.echo" {
		var r struct {
			Turn uint32 `json:"turn"`
			Line string `json:"line"`
		}
		if json.Unmarshal(raw, &r) == nil && p.ClientID != "" && (event == proto.EventTurnStarted && r.Turn != 0 || event == "session.echo" && r.Line != "") {
			if queue, ok := st.(logicalSwitchStore); ok {
				input, err := queue.ConversationUnresolvedInput(ctx, c.MachineID, c.SessionID)
				if err != nil {
					return false
				}
				if input != nil && needsNativeApplication(a, input.DispatchID) {
					if input.ClientMsgID == p.ClientID && input.Epoch == c.Epoch {
						s.logical.wake(c.MachineID, c.SessionID)
					}
					if event == "session.echo" {
						return false
					}
					// Preserve the turn boundary without attributing unproved input.
					p.ClientID = ""
				} else if err := queue.ObserveConversationInput(ctx, c.MachineID, c.SessionID, p.ClientID, c.Epoch, true); err != nil {
					s.logf("assistant: record applied segment input: %v", err)
				} else {
					if event == proto.EventTurnStarted {
						s.restoreLogicalRun(ctx, queue, c, p.ClientID)
					}
					s.logical.wake(c.MachineID, c.SessionID)
				}
			}
		}
	}
	p.SessionID = c.SessionID
	if p.MachineID != nil {
		p.MachineID = &c.MachineID
	}
	s.logicalEmit(c.MachineID, event, p)
	return false
}

func (s *Service) logicalEmit(machine, event string, value any) {
	raw, err := json.Marshal(value)
	if err != nil {
		return
	}
	if s.nodeEvent(machine, event, raw) {
		s.hub.Tell(devicewire.EventNode, devicewire.NodeEvent{MachineID: machine, Event: event, Params: raw})
	}
}

// Rebind subscriptions after the committed epoch, including channels' follows.
// A zero-width bridge preserves the shared integer boundary for an idle target.
func (s *Service) logicalRebind(ctx context.Context, c *managerstore.LogicalConversation) {
	if c == nil {
		return
	}
	ctx = context.WithValue(ctx, logicalTransportKey{}, nil)
	s.logicalChanged()
	if publisher, ok := s.physicalDevices().(interface{ ReportState() }); ok {
		publisher.ReportState()
	}
	a, ok := c.Active()
	if !ok {
		return
	}
	for _, retired := range c.Segments {
		if retired.State == "retired" || retired.State == "abandoned" {
			_, _ = s.logicalPhysical(ctx, retired.MachineID, "session.unwatch", map[string]any{"session_id": retired.SessionID})
			if physical := s.physicalDevices(); physical != nil {
				_ = physical.Follow(ctx, retired.MachineID, retired.SessionID, false)
			}
		}
	}
	if c.Epoch > 1 {
		_, _ = s.logicalPhysical(ctx, a.MachineID, "assistant.segment.restore", map[string]any{"session_id": a.SessionID})
	}
	s.logical.mu.Lock()
	watch := append(json.RawMessage(nil), s.logical.watches[[2]string{c.MachineID, c.SessionID}]...)
	s.logical.mu.Unlock()
	if len(watch) > 0 {
		var p map[string]any
		_ = json.Unmarshal(watch, &p)
		p["session_id"] = a.SessionID
		p["since_seq"] = 0
		p["history"] = a.SourceHistory
		_, _ = s.logicalPhysical(ctx, a.MachineID, "session.watch", p)
	}
	if s.followed(c.MachineID, c.SessionID) {
		_ = s.physicalDevices().Follow(ctx, a.MachineID, a.SessionID, true)
	}
	s.logicalEmit(c.MachineID, "session.items", map[string]any{"session_id": c.SessionID, "items": []proto.Item{}, "history": c.History, "from_seq": a.Offset, "to_seq": a.Offset})
	if s.devs != nil {
		if list, known := s.devs.Sessions(c.MachineID); known {
			s.setSessions(c.MachineID, list)
		}
	}
}

// A run belongs only to a matching native start. A late receipt alone cannot
// attach its review permissions to an unrelated running or future turn.
func (s *Service) restoreLogicalRun(ctx context.Context, st logicalSwitchStore, c *managerstore.LogicalConversation, client string) {
	key := s.sessionKey(c.MachineID, c.SessionID)
	if s.supervise.runs.NativeApplied(key, client) {
		return
	}
	input, err := st.ConversationUnresolvedInput(ctx, c.MachineID, c.SessionID)
	if err != nil || input == nil || input.ClientMsgID != client || !input.Applied {
		return
	}
	var q logicalInput
	if json.Unmarshal(input.Payload, &q) != nil || len(q.Targets) == 0 {
		return
	}
	delivery := supervision.DeliveryID(supervision.WithDelivery(ctx, q.Receipts))
	if delivery == "" || client != delivery && client != "segment-once:"+delivery {
		return
	}
	finish := s.supervise.runs.OfferTurn(key, q.Targets, q.Receipts, false, time.Now())
	s.supervise.runs.NativeApplied(key, client)
	if u := finish(true); len(u.Targets) > 0 {
		s.recordSupervisionRuns(ctx, u)
	}
}
