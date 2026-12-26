package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/causality"
	"github.com/shannon0321/jarvis/server/internal/assistant/inboxconsumers"
	"github.com/shannon0321/jarvis/server/internal/assistant/inboxingest"
	"github.com/shannon0321/jarvis/server/internal/assistant/inboxview"
	"github.com/shannon0321/jarvis/server/internal/assistant/schedule/schedcron"
	"github.com/shannon0321/jarvis/server/internal/assistant/wiring"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/wiringstore"
	"github.com/shannon0321/jarvis/server/internal/extmgr"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (s *Service) inboxRoutes() {
	if len(s.lifecycleHooks.InboxObserveRules()) > 0 {
		s.consumers.RulesChanged()
	}
	s.hookRules.OnChange(s.consumers.RulesChanged)
	s.newInboxIngestDomain().RegisterRoutes(s.handle)
	s.inboxView().RegisterRoutes(s.handle)
	s.consumers.RegisterRoutes(s.handle)
}

// newInboxConsumers is what handles the Inbox's new items (assistant/inboxconsumers).
func (s *Service) newInboxConsumers() *inboxconsumers.Domain {
	rules := &inboxRules{s: s}
	return inboxconsumers.New(inboxconsumers.Dependencies{Store: s.tracedDeliveries(storeOf[inboxconsumers.Store](s)), Book: inboxReader{s},
		Agents: inboxAgents{s}, Rules: rules, Clock: inboxClock{}, Logf: s.logf, NextCron: rules.nextCron,
		Handle:  func(ctx context.Context, id, version string) error { return s.inbox.Handle(ctx, id, version) },
		Changed: func(ctx context.Context) { s.hub.InboxChanged(ctx, assistantwire.InboxChanged{}) }})
}

// inboxRules are the manager's lifecycle hooks, the one evaluator, as the Inbox's consumers read them. The hooks are
// wired after the consumers and again with the extensions, so each call reads them as they are.
type inboxRules struct {
	s    *Service
	zone atomic.Pointer[time.Location]
}

func (a *inboxRules) Gate(in hookwire.Invocation) (hookwire.Decision, string) {
	if a.s.pauses.braked.Load() {
		return hookwire.Decision{Action: hookwire.Pass}, ""
	}
	return a.s.lifecycleHooks.InboxGate(in)
}

func (a *inboxRules) MatchObserve(in hookwire.Invocation) []hookwire.RuleConfig {
	if a.s.pauses.braked.Load() {
		return nil
	}
	return a.s.lifecycleHooks.MatchObserve(in)
}

func (a *inboxRules) InboxObserveRules() []hookwire.RuleConfig {
	if a.s.pauses.braked.Load() {
		return nil
	}
	return a.s.lifecycleHooks.InboxObserveRules()
}

func (a *inboxRules) Execute(ctx context.Context, rule hookwire.RuleConfig, in hookwire.Invocation) (hookwire.Decision, error) {
	return a.s.lifecycleHooks.Execute(ctx, rule, in)
}

func (a *inboxRules) Refresh() {
	ctx := context.Background()
	a.s.hookPauses(ctx)
	a.zone.Store(a.s.location(ctx))
	a.s.lifecycleHooks.Refresh()
}

func (a *inboxRules) nextCron(expr string, after time.Time) (time.Time, error) {
	return nextInboxCron(expr, after, a.zone.Load())
}

func nextInboxCron(expr string, after time.Time, loc *time.Location) (time.Time, error) {
	cron, err := schedcron.Parse(expr)
	if err != nil {
		return time.Time{}, err
	}
	next := cron.Next(after, loc)
	if next.IsZero() {
		return time.Time{}, errors.New("cron has no occurrence")
	}
	return next, nil
}

// inboxReader reads the Inbox, which is built after its consumers.
type inboxReader struct{ s *Service }

func (a inboxReader) RecentArrivals(ctx context.Context, since time.Time) (map[string]string, error) {
	return a.s.inbox.RecentArrivals(ctx, since)
}

func (a inboxReader) Event(ctx context.Context, id string) (assistantwire.InboxEvent, bool, error) {
	return a.s.inbox.Event(ctx, id)
}

// inboxAgents sends Inbox items to conversations for their consumers.
type inboxAgents struct{ s *Service }

// Deliver sends an item the owner asked the main conversation to take, by "Send to Main" or a retry: fenced as outside
// content, once under the run's id, the way a push's own delivery goes.
func (a inboxAgents) Deliver(ctx context.Context, _ inboxconsumers.AgentTarget, req inboxconsumers.AgentDeliveryRequest) (string, bool, error) {
	ev := req.Event
	text := prompts.RenderOwnerSentInboxMessage(prompts.ExternalInboxMessage{Language: answerLanguage(a.s.hello(ctx).Locale),
		ID: req.RunID, ItemID: ev.ItemID, Source: ev.Source, Sender: ev.Sender, Title: ev.Title,
		Timestamp: ev.ArrivedAt.UTC().Format(time.RFC3339), Content: ev.Text})
	if req.Batch != nil {
		raw, err := json.Marshal(req.Batch)
		if err != nil {
			return "", false, err
		}
		text = prompts.RenderObservedInboxBatch(prompts.ExternalInboxMessage{Language: answerLanguage(a.s.hello(ctx).Locale),
			ID: req.RunID, ItemID: ev.ItemID, Source: ev.Source, Title: ev.Title, Content: string(raw), OmittedCount: req.Batch.OmittedCount})
	}
	target, code, err := inboxIngestAdapter{a.s}.DeliverMain(ctx, inboxingest.MainMessage{ItemID: ev.ItemID, OnceID: req.RunID,
		Source: ev.Source, Title: ev.Title, Text: text, Observe: req.Batch != nil})
	var lost inboxingest.UnknownDelivery
	switch {
	case err == nil:
		if req.Batch == nil {
			a.s.inbox.RecordMainForward(ctx, ev.ItemID, target.MachineID, target.SessionID)
		}
		return "session:" + target.MachineID + "/" + target.SessionID, false, nil
	case code == inboxingest.CodeNoMainConversation:
		return "", false, inboxconsumers.Refused{Err: errors.New(i18n.T(a.s.lang(ctx), "assistant-inboxview.err_no_main"))}
	case code == inboxingest.CodeWorkAssistant:
		return "", false, inboxconsumers.Refused{Err: errors.New(i18n.Localize(err, a.s.lang(ctx)))}
	}
	return "", errors.As(err, &lost), err
}

// inboxView is the owner's Inbox view (assistant/inboxview), with its triage records; it keeps no state of its own.
func (s *Service) inboxView() *inboxview.Domain {
	return inboxview.New(inboxview.Dependencies{Book: s.inbox, Store: storeOf[inboxview.Store](s), Flow: s.consumers})
}

func (s *Service) newInboxIngestDomain() *inboxingest.Domain {
	a := inboxIngestAdapter{s: s}
	return inboxingest.New(inboxingest.Dependencies{
		Store:     s.tracedReceipts(storeOf[inboxingest.Store](s)),
		Book:      s.inbox,
		Deliverer: a,
		Language:  func(ctx context.Context) string { return answerLanguage(s.hello(ctx).Locale) },
		Logf:      s.logf,
	})
}

// tracedReceipts and tracedDeliveries record each delivery's outcome in the wiring's record as it is settled, by a
// push's own hand-off and by the consumers' runner alike.
func (s *Service) tracedReceipts(store func() inboxingest.Store) func() inboxingest.Store {
	return func() inboxingest.Store {
		if st := store(); st != nil {
			return receiptStore{st, s}
		}
		return nil
	}
}

func (s *Service) tracedDeliveries(store func() inboxconsumers.Store) func() inboxconsumers.Store {
	return func() inboxconsumers.Store {
		if st := store(); st != nil {
			return deliveryStore{st, s}
		}
		return nil
	}
}

type receiptStore struct {
	inboxingest.Store
	s *Service
}

func (r receiptStore) SettleInboxDelivery(ctx context.Context, row db.InboxDelivery) error {
	return r.s.traceDelivery(row, r.Store.SettleInboxDelivery(ctx, row))
}

type deliveryStore struct {
	inboxconsumers.Store
	s *Service
}

func (d deliveryStore) SettleInboxBatch(ctx context.Context, rows []db.InboxDelivery, breaker int) error {
	if err := d.Store.SettleInboxBatch(ctx, rows, breaker); err != nil {
		return err
	}
	for _, row := range rows {
		if row.State != assistantwire.InboxDeliverySkipped {
			return d.s.traceDelivery(row, nil)
		}
	}
	return d.s.traceDelivery(rows[0], nil)
}

// traceDelivery records a delivery that was settled; one that waits to go again has no outcome yet.
func (s *Service) traceDelivery(row db.InboxDelivery, err error) error {
	if err == nil && row.State != assistantwire.InboxDeliveryPending {
		s.wiringTrace.Publish(assistantwire.WiringTraceRow{Domain: assistantwire.WiringDomainInbox, Event: "InboxDelivery",
			Plane: string(hookwire.Manager), Stage: "deliver", RuleID: row.RuleID, ReceiptID: row.RunID, Outcome: row.State})
	}
	return err
}

type inboxIngestAdapter struct{ s *Service }

// InboxItemsJSON is the read adapter for the owner's Inbox view.
func (s *Service) InboxItemsJSON(ctx context.Context) ([]json.RawMessage, error) {
	return s.inbox.InboxItemsJSON(ctx)
}

// SetInboxItemDone is the owner's filing adapter.
func (s *Service) SetInboxItemDone(ctx context.Context, id string, done bool) error {
	return s.inbox.SetInboxItemDone(ctx, id, done)
}

func (s *Service) InboxItemJSON(ctx context.Context, id string) (json.RawMessage, bool) {
	return s.inbox.InboxItemJSON(ctx, id)
}

func (s *Service) InboxForget(ctx context.Context, source string) (int, error) {
	return s.inbox.InboxForget(ctx, source)
}

func (s *Service) InboxRepoMutes(ctx context.Context, params assistantwire.InboxRepoMutes) ([]string, error) {
	return s.inbox.InboxRepoMutes(ctx, params)
}

func (a inboxIngestAdapter) DeliverMain(ctx context.Context, msg inboxingest.MainMessage) (inboxingest.MainTarget, string, error) {
	cfg := a.s.settings(ctx)
	machine := cfg.mainRouteMachine()
	if cfg.Main == "" || machine == "" {
		return inboxingest.MainTarget{}, inboxingest.CodeNoMainConversation, errors.New("no main conversation is configured")
	}
	if a.s.isWorkMachine(machine) {
		return inboxingest.MainTarget{}, inboxingest.CodeWorkAssistant, errWorkAssistant
	}
	if err := a.s.conversationAvailable(ctx, machine, cfg.Main); err != nil {
		return inboxingest.MainTarget{}, inboxingest.CodeMainUnavailable, err
	}
	params, err := a.s.sendParams(ctx, SendParams{MachineID: machine, SessionID: cfg.Main, VerbatimText: true, Params: map[string]any{
		"session_id": cfg.Main, "text": msg.Text, "once_id": msg.OnceID, "resume_only": true,
		"message_source": &proto.MessageSource{Kind: proto.SourceInbox, Title: clip(oneLine(msg.Source+": "+msg.Title), 80), TurnID: msg.OnceID},
	}})
	if err != nil {
		return inboxingest.MainTarget{}, "", err
	}
	if msg.Observe {
		cause, _ := causality.RuleWork(hookwire.CausalContext{RootID: msg.OnceID, Trust: hookwire.TrustExternalUntrusted})
		ctx = causality.WithContext(ctx, cause)
	}
	if err := a.s.call(ctx, machine, DeviceAssistantSend, params, nil); err != nil {
		if scheduledUnknown(err) { // the Inbox's runner sends again by itself what did not go
			err = inboxingest.UnknownDelivery{Err: err}
		}
		return inboxingest.MainTarget{}, "", err
	}
	return inboxingest.MainTarget{MachineID: machine, SessionID: cfg.Main}, "", nil
}

// wiringInbox is the Inbox as Settings › Wiring reads it: its flow, its ledger's rules, and the ways into it.
type wiringInbox struct{ s *Service }

func (w wiringInbox) Flow(ctx context.Context) (assistantwire.InboxFlowSnapshot, error) {
	return w.s.consumers.Flow(ctx)
}

func (w wiringInbox) Facts(ctx context.Context, since time.Time) (wiringstore.InboxFacts, error) {
	st, ok := wiringstore.Of(w.s.store())
	if !ok {
		return wiringstore.InboxFacts{}, errors.New("no database on this manager")
	}
	return st.InboxWiring(ctx, since)
}

func (w wiringInbox) Runs(ctx context.Context, ruleID string, limit int) ([]assistantwire.InboxDeliverySummary, error) {
	runs, err := w.s.consumers.Runs(ctx, ruleID, limit)
	return runs.Runs, err
}

// Channels are the chat plugins that talk with the assistant, the connectors the Inbox can pull from and the sources
// that pushed in the last seven days, from what the manager holds: no program or account is asked.
func (w wiringInbox) Channels(ctx context.Context) ([]wiring.Channel, error) {
	var out []wiring.Channel
	views, err := w.s.channelsNow(ctx)
	if err != nil {
		return nil, err
	}
	for _, v := range views {
		if !v.Installed || v.Source != channel.SourcePlugin || v.Kind != channel.KindIM && v.Kind != channel.KindMention {
			continue
		}
		c := wiring.Channel{Class: wiring.ChatPlugins, ID: v.ID, Title: v.Name, Coverage: "observed", State: "enabled",
			DirectMain: w.directMain(ctx, v), Toggle: &assistantwire.WiringToggle{Extension: v.Plugin, Point: "channel", ID: v.ID}}
		switch v.State {
		case channel.StateNotConnected:
			c.State = "unauthenticated"
		case channel.StateDisabled:
			c.State = "disabled"
		case channel.StateError:
			c.State = "read_error"
		}
		if !v.LastEventAt.IsZero() {
			at := v.LastEventAt.UTC()
			c.LastEventAt = &at
		}
		out = append(out, c)
	}
	if ext, ok := w.s.ext.(interface {
		WiringSources(context.Context) ([]extmgr.WiringSource, bool)
	}); ok {
		sources, _ := ext.WiringSources(ctx)
		for _, src := range sources {
			if src.Kind == extmgr.WiringConnector && src.Pulls {
				out = append(out, wiringConnectorChannel(src))
			}
		}
	}
	pushes, err := w.s.inbox.PushSources(ctx, time.Now().Add(-7*24*time.Hour))
	if err != nil {
		return nil, err
	}
	for _, p := range pushes {
		at := p.LastAt.UTC()
		// The push route is open; whether the sender is well nothing here can tell, and its name is what it says.
		out = append(out, wiring.Channel{Class: wiring.HTTPPush, ID: p.Name, Title: p.Name, State: "enabled",
			Source: assistantwire.InboxPushSource + p.Name, Coverage: "unobserved", TrustSelfReported: true, Received: p.Received,
			LastEventAt: &at})
	}
	return out, nil
}

// directMain: the channel talks with the main conversation: the owner's choice of target, else a chat's default.
func (w wiringInbox) directMain(ctx context.Context, v channel.View) bool {
	c := &w.s.chans
	c.mu.Lock()
	defer c.mu.Unlock()
	w.s.loadChannelsLocked(ctx)
	target := w.s.channelPrefLocked(v.ID).Target
	if target == nil {
		return v.Kind == channel.KindIM
	}
	return target.Kind == channel.TargetMain
}

// wiringConnectorChannel is a connector's way into the Inbox, by its last read: enabled but never read is unobserved.
func wiringConnectorChannel(src extmgr.WiringSource) wiring.Channel {
	c := wiring.Channel{Class: wiring.Connectors, ID: src.ID, Title: src.Name, Source: src.ID, Coverage: "observed",
		State: "enabled"}
	switch {
	case !src.Enabled, !src.Inbox, src.State == connector.StateDisabled, src.State == connector.StateNotConfigured:
		c.State = "disabled"
	case src.State == connector.StateNotSignedIn, src.State == connector.StateNoPermission:
		c.State = "unauthenticated"
	case src.State == connector.StateError, src.State == connector.StateRateLimited:
		c.State = "read_error"
	case src.State != connector.StateOK || src.LastSync.IsZero():
		c.State, c.Coverage = "unobserved", "unobserved"
	}
	if !src.LastSync.IsZero() {
		at := src.LastSync.UTC()
		c.LastObservedAt = &at
	}
	if !src.LastEvent.IsZero() {
		at := src.LastEvent.UTC()
		c.LastEventAt = &at
	}
	if src.Extension != "" {
		c.Toggle = &assistantwire.WiringToggle{Extension: src.Extension, Point: src.Point, ID: src.ID}
	}
	return c
}
