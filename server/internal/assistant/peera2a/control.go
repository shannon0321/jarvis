package peera2a

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/egressguard"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const ConnectionKey = "connections.a2a"

type Credentials interface {
	ScopedCredentials(context.Context, string) (bus.CredentialMatches, error)
}
type Control struct {
	Credentials Credentials
	Current     func(context.Context, string, string) (proto.Session, string, error)
	Present     func(context.Context, proto.Interaction, approval.Operation) error
	Signal      func()
}

type changeInput struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Binding    string `json:"binding"`
	Trust      string `json:"trust_zone"`
	Credential string `json:"credential_ref"`
	Card       string `json:"card_url"`
	Endpoint   string `json:"endpoint_url"`
	Version    int64  `json:"version"`
	Intent     string `json:"intent"`
	Operation  string `json:"operation_id"`
}
type settingsInput struct {
	Action string          `json:"action"`
	Key    string          `json:"key"`
	Value  json.RawMessage `json:"value"`
}

// exact rejects duplicate names, case aliases, nulls and extraneous fields before decoding.
func exact(raw []byte, dst any, keys ...string) bool {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if start, _ := d.Token(); start != json.Delim('{') {
		return false
	}
	for d.More() {
		k, e := d.Token()
		if e != nil {
			return false
		}
		i := slices.Index(keys, k.(string))
		if i < 0 {
			return false
		}
		keys[i] = ""
		var v json.RawMessage
		if k == "" || d.Decode(&v) != nil || string(v) == "null" {
			return false
		}
	}
	return json.Unmarshal(raw, dst) == nil
}

var errControl = errors.New("connection_review_unavailable")

func parseControl(raw []byte) (string, changeInput, error) {
	var a settingsInput
	var v changeInput
	if len(raw) > 4096 || !exact(raw, &a, "action", "key", "value") || a.Key != ConnectionKey {
		return "", v, errControl
	}
	if a.Action == "list" && a.Value == nil {
		return "get", v, nil
	}
	switch a.Action {
	case "get":
		if a.Value == nil || exact(a.Value, &v, "id") && ValidPeerID(v.ID) || exact(a.Value, &v, "operation_id") && strings.HasPrefix(v.Operation, "pair_") {
			return "get", v, nil
		}
	case "add":
		if !exact(a.Value, &v, "id", "name", "binding", "trust_zone", "credential_ref", "card_url", "endpoint_url") || !ValidPeerID(v.ID) || strings.TrimSpace(v.Name) == "" || utf8.RuneCountInString(v.Name) > maxNameRunes || hasControl(v.Name) || strings.ContainsFunc(v.Name, func(r rune) bool { return unicode.Is(unicode.Cf, r) }) {
			break
		}
		if v.Trust == "" {
			v.Trust = "external"
		}
		if !a2awire.TrustZone(v.Trust).Valid() {
			break
		}
		switch a2awire.Binding(v.Binding) {
		case a2awire.BindingReversePullLease:
			if v.Card == "" && v.Endpoint == "" && (v.Credential == "existing-match" || v.Credential == "new") {
				return "register", v, nil
			}
		case a2awire.BindingStandardA2A:
			if v.Endpoint == "" && v.Credential == "" && publicURL(v.Card) {
				return "discover", v, nil
			}
		case a2awire.BindingPersonaPush:
			if v.Card == "" && v.Credential == "" && publicURL(v.Endpoint) {
				return "direct", v, nil
			}
		}
	case "remove", "test":
		if exact(a.Value, &v, "id", "version") && ValidPeerID(v.ID) && v.Version > 0 {
			if a.Action == "test" {
				return "test", v, nil
			}
			return "revoke", v, nil
		}
	case "set":
		if exact(a.Value, &v, "id", "version", "intent", "trust_zone") && ValidPeerID(v.ID) && v.Version > 0 {
			switch v.Intent {
			case "pause", "resume", "rotate":
				if v.Trust == "" {
					return v.Intent, v, nil
				}
			case "trust":
				if a2awire.TrustZone(v.Trust).Valid() {
					return v.Intent, v, nil
				}
			}
		}
	}
	return "", v, errControl
}

func publicURL(raw string) bool {
	if raw == "" || len(raw) > maxURLLen || strings.ContainsAny(raw, "?#@\\") || hasControl(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || u.RawPath != "" {
		return false
	}
	_, err = egressguard.CheckURL(raw, egressguard.Options{Policy: egressguard.PublicOnly})
	return err == nil
}

func instance(row proto.Session) string {
	if row.SourceInstanceID != "" {
		return row.SourceInstanceID
	}
	if at := row.StartedAt(); !at.IsZero() {
		return at.UTC().Format(time.RFC3339Nano)
	}
	return ""
}

func (d *Domain) Manage(ctx context.Context, machine, session string, raw json.RawMessage) proto.ToolResult {
	var asked struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(raw, &asked) == nil && asked.Action == "describe" {
		return proto.TextResult(prompts.SettingsConnections(), false)
	}
	result, err := d.manage(ctx, machine, session, raw)
	if err != nil {
		return proto.TextResult("connection_review_unavailable", true)
	}
	return proto.TextResult(string(mustJSON(result)), false)
}

func (d *Domain) manage(ctx context.Context, machine, session string, raw json.RawMessage) (any, error) {
	ctrl := d.deps.Control
	proof := devicewire.SourcePermissionFrom(ctx)
	age := d.now().Sub(proof.At)
	if ctrl.Current == nil || ctrl.Credentials == nil || !proof.Matches(session, "persona_settings", raw) || age < -5*time.Second || age > time.Minute {
		return nil, errControl
	}
	row, input, err := ctrl.Current(ctx, machine, session)
	if err != nil || instance(row) == "" || input == "" {
		return nil, errControl
	}
	action, v, err := parseControl(raw)
	if err != nil {
		return nil, err
	}
	st, err := d.store()
	if err != nil {
		return nil, err
	}
	if action == "get" {
		if v.Operation != "" {
			op, err := d.ConnectionOperation(ctx, v.Operation)
			return map[string]any{"state": op.State, "checked_at": op.UpdatedAt}, err
		}
		if v.ID == "" {
			return map[string]any{"add": []string{"id", "name", "binding", "trust_zone", "credential_ref", "card_url", "endpoint_url"}, "set": []string{"id", "version", "intent", "trust_zone"}, "intents": []string{"pause", "resume", "rotate", "trust"}, "test_remove": []string{"id", "version"}}, nil
		}
		p, found, err := st.A2APeer(ctx, v.ID)
		if !found {
			return map[string]any{"code": CodePeerUnknown}, err
		}
		return map[string]any{"id": p.ID, "version": p.ConfigVersion, "binding": bindingOf(p), "enabled": p.Enabled, "trust_zone": p.TrustZone, "last_contact_at": decodeV1(p).LastPullAt, "task_verified": false, "card_state": p.ReviewState, "authentication": "unknown"}, err
	}
	if ctrl.Present == nil {
		return nil, errControl
	}
	gen, ver, err := d.ConnectionVersion(ctx, v.ID)
	if err != nil || ver != v.Version {
		return nil, errStaleConnection
	}
	matches, err := ctrl.Credentials.ScopedCredentials(ctx, extwire.A2ALeasePrefix+v.ID)
	if err != nil || matches.Issuer == "" || matches.ManagerID == "" {
		return nil, errControl
	}
	c := ConnectionChange{OperationID: "pair_" + d.random(16), PeerID: v.ID, Generation: gen, ConfigVersion: ver, Action: action, Name: v.Name, TrustZone: v.Trust, Binding: v.Binding, CardURL: v.Card, Endpoint: v.Endpoint, ExpiresAt: d.now().Add(10 * time.Minute),
		Watch: managerstore.ConnectionWatch{Machine: machine, Session: session, Instance: instance(row)}}
	c.Source = input
	c.Issuer, c.Manager = matches.Issuer, matches.ManagerID
	c.Proof = proof.Digest + "/" + proof.Generation
	if ver > 0 {
		err = st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
			p, found, err := tx.Peer(v.ID)
			if err != nil || !found || p.ConfigVersion != ver || p.IdentityGeneration != gen {
				return errStaleConnection
			}
			a, err := tx.Identity(p.ID, gen)
			if err != nil {
				return err
			}
			if a.Issuer != c.Issuer || a.ManagerID != c.Manager || a.RevokedAt != nil {
				return errControl
			}
			c.Binding, c.Name, c.PreviousTrust, c.Endpoint, c.CardURL = bindingOf(p), p.Name, p.TrustZone, p.EndpointURL, p.CardURL
			if c.TrustZone == "" {
				c.TrustZone = p.TrustZone
			}
			switch action {
			case "resume":
				if p.Enabled || strings.HasPrefix(a.CredentialID, "pending:") {
					return errControl
				}
			case "pause", "test":
				if !p.Enabled {
					return errControl
				}
			case "rotate":
				if !leased(c.Binding) {
					return errControl
				}
			}
			work, err := tx.OpenTasks(p)
			if err != nil {
				return err
			}
			c.Open = len(work)
			if action == "rotate" && c.Open != 0 {
				return errControl
			}
			if leased(c.Binding) && !strings.HasPrefix(a.CredentialID, "pending:") {
				c.Previous = a.CredentialID
				if action != "revoke" && action != "pause" && action != "rotate" && !containsGrant(matches, c.Previous) {
					return errControl
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if action == "register" || action == "rotate" {
		id := "pending:" + c.OperationID
		if v.Credential == "existing-match" && len(matches.Matches) > 1 {
			id = "choice:" + c.OperationID
			c.Candidates = slices.Clone(matches.Matches)
		}
		if v.Credential == "existing-match" && len(matches.Matches) == 1 {
			id = matches.Matches[0].ID
		}
		c.Grant = LeaseCredential{Issuer: c.Issuer, ManagerID: c.Manager, ID: id, Role: "scoped", Scopes: []string{extwire.A2ALeasePrefix + c.PeerID}}
	}
	// A direct registration has a single receipt and watch. Resolve the endpoint
	// before pinning that operation, then recheck the caller before applying it.
	if action == "discover" && approval.Settings(ctx) == approval.Direct {
		c, err = d.discoverConnection(ctx, c)
		if err != nil {
			return nil, err
		}
	}
	return d.present(ctx, c)
}

func (d *Domain) discoverConnection(ctx context.Context, c ConnectionChange) (ConnectionChange, error) {
	found, err := d.Discover(ctx, DiscoverRequest{URL: c.CardURL})
	if err != nil || found.JWS.Status == "failed" {
		return c, approval.ErrNotApplied
	}
	c.Signature = found.JWS.Status
	c.Action, c.CardURL, c.Hash = "standard", found.CardURL, found.CardSHA256
	for _, iface := range found.Interfaces {
		if iface.Supported {
			c.Endpoint = iface.URL
			break
		}
	}
	if !publicURL(c.Endpoint) || !publicURL(c.CardURL) {
		return c, approval.ErrNotApplied
	}
	return c, nil
}

type grantSelection struct{}

func containsGrant(matches bus.CredentialMatches, id string) bool {
	return slices.ContainsFunc(matches.Matches, func(m bus.CredentialMatch) bool { return m.ID == id })
}

func (d *Domain) present(ctx context.Context, c ConnectionChange) (any, error) {
	ctrl := d.deps.Control
	c.Watch.Operation = c.OperationID
	ix := proto.Interaction{ID: "ix_" + d.random(16), MachineID: c.Watch.Machine, SessionID: c.Watch.Session, Kind: proto.IxPermission, ToolName: proto.ConnectionTool, CreatedAt: d.now(), ExpiresAt: c.ExpiresAt}
	// Only the owner's device can issue, select or retire a scoped credential.
	direct := approval.Settings(ctx) == approval.Direct && len(c.Candidates) == 0 &&
		!strings.HasPrefix(c.Grant.ID, "pending:") && !(c.Action == "revoke" && c.Previous != "")
	c.Approval = ix.ID
	if direct {
		c.Approval = c.OperationID
	}
	op, err := d.PrepareConnection(ctx, c)
	if err != nil || op.State != "pending" {
		return nil, errControl
	}
	card := &proto.ConnectionApproval{Operation: c.OperationID, Digest: op.Digest, Issuer: c.Issuer, Manager: c.Manager, Action: c.Action, Peer: c.PeerID, Name: c.Name, Binding: c.Binding, Trust: c.TrustZone, PreviousTrust: c.PreviousTrust, Open: c.Open, Destination: c.CardURL, Endpoint: c.Endpoint}
	if c.Grant.ID != "" {
		card.Credential = "existing"
		if strings.HasPrefix(c.Grant.ID, "pending:") {
			card.Credential = "new"
		}
	}
	if c.Action == "revoke" || c.Action == "rotate" {
		card.Retire = c.Previous
	}
	card.Signature = c.Signature
	for _, candidate := range c.Candidates {
		card.Credential = "choice"
		sum := sha256.Sum256([]byte(op.Digest + "/" + candidate.ID))
		card.Choices = append(card.Choices, proto.ConnectionChoice{Hint: candidate.ID[max(0, len(candidate.ID)-6):], Created: candidate.CreatedAt, Digest: hex.EncodeToString(sum[:])})
	}
	ix.Connection = card
	apply := func(ctx context.Context, choice string) (string, error) {
		row, input, err := ctrl.Current(ctx, ix.MachineID, ix.SessionID)
		if err != nil || instance(row) != c.Watch.Instance || input != c.Source {
			return "", approval.ErrStale
		}
		grants, err := ctrl.Credentials.ScopedCredentials(ctx, extwire.A2ALeasePrefix+c.PeerID)
		if err != nil || grants.Issuer != c.Issuer || grants.ManagerID != c.Manager {
			return "", approval.ErrNotApplied
		}
		if len(c.Candidates) > 0 {
			i := slices.IndexFunc(card.Choices, func(v proto.ConnectionChoice) bool { return v.Digest == choice })
			if i < 0 || !containsGrant(grants, c.Candidates[i].ID) {
				return "", approval.ErrStale
			}
			ctx = context.WithValue(ctx, grantSelection{}, c.Candidates[i].ID)
		}
		if card.Credential == "existing" && (len(grants.Matches) != 1 || !containsGrant(grants, c.Grant.ID)) {
			return "", approval.ErrStale
		}
		if c.Previous != "" && c.Action != "pause" && c.Action != "revoke" && c.Action != "rotate" && !containsGrant(grants, c.Previous) {
			return "", approval.ErrStale
		}
		if c.Action == "test" && standard(c.Binding) {
			st, err := d.store()
			if err != nil {
				return "", approval.ErrNotApplied
			}
			p, found, err := st.A2APeer(ctx, c.PeerID)
			if err != nil || !found || !p.Enabled || p.ConfigVersion != c.ConfigVersion || p.IdentityGeneration != c.Generation {
				return "", approval.ErrStale
			}
			next, err := d.refreshCard(ctx, p)
			if err != nil {
				return "", approval.ErrNotApplied
			}
			if next.ReviewState != ReviewApproved || next.EndpointURL != c.Endpoint {
				if err := replaceConnection(ctx, st, &next, nil); err != nil {
					return "", approval.ErrStale
				}
				return "", approval.ErrStale
			}
		}
		if c.Action == "discover" {
			next, err := d.discoverConnection(ctx, c)
			if err != nil {
				return "", err
			}
			next.OperationID = "pair_" + d.random(16)
			if _, err = d.present(ctx, next); err != nil {
				return "", approval.ErrNotApplied
			}
		}
		row, input, err = ctrl.Current(ctx, ix.MachineID, ix.SessionID)
		if err != nil || instance(row) != c.Watch.Instance || input != c.Source {
			return "", approval.ErrStale
		}
		receipt, err := d.ResolveConnection(ctx, c, true)
		if err != nil {
			return "", errControl
		}
		if receipt.State == "stale" || receipt.State == "expired" {
			return "", approval.ErrStale
		}
		if ctrl.Signal != nil {
			ctrl.Signal()
		}
		return receipt.State, nil
	}
	discard := func(ctx context.Context, status string) {
		if status != "resolved" {
			_, _ = d.ResolveConnection(ctx, c, false)
		}
	}
	if direct {
		state, err := apply(ctx, "")
		if err != nil {
			discard(ctx, "cancelled")
			return nil, err
		}
		return map[string]any{"operation_id": op.ID, "state": state}, nil
	}
	confirmed := func(ctx context.Context, r proto.Resolution) (string, error) {
		if !r.UserAllowed() {
			return "", approval.ErrStale
		}
		return apply(ctx, r.Action)
	}
	if err := ctrl.Present(ctx, ix, approval.Operation{Apply: confirmed, Discard: discard}); err != nil {
		discard(ctx, "cancelled")
		return nil, err
	}
	return map[string]any{"operation_id": op.ID, "interaction_id": ix.ID, "state": op.State, "expires_at": c.ExpiresAt}, nil
}

// AppliedCall pins the top-level native invocation and its preceding authenticated input.
func AppliedCall(items []proto.Item, source string, proof proto.SourcePermission) bool {
	if source == "" || len(items) < 2 {
		return false
	}
	user := items[0]
	if user.ClientMsgID != source || user.Role != "user" || user.Kind != proto.KindText || user.From != "" || user.Source != nil || user.Injected != nil || user.Queued || user.Wake {
		return false
	}
	for i := len(items) - 1; i > 0; i-- {
		it := items[i]
		if it.Wake || it.Role == "user" && it.Kind == proto.KindText {
			return false
		}
		if it.Kind != proto.KindToolUse && it.Kind != proto.KindToolResult {
			continue
		}
		if it.Kind != proto.KindToolUse || it.Role != "assistant" || it.ToolUseID == "" || it.From != "" || it.Task != nil {
			return false
		}
		if user.Facets != nil && user.Facets.TurnID != "" && (it.Facets == nil || it.Facets.TurnID != user.Facets.TurnID) {
			return false
		}
		name := it.ToolName
		args := it.ToolInput
		if name == "persona_call" || strings.HasSuffix(name, "__persona_call") {
			var call struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if json.Unmarshal(args, &call) != nil {
				return false
			}
			name, args = call.Name, call.Arguments
		}
		return (name == "persona_settings" || strings.HasSuffix(name, "__persona_settings")) && proof.Matches(proof.Session, "persona_settings", args)
	}
	return false
}

func (d *Domain) attachGrant(ctx context.Context, operation, id string) error {
	caller := devicewire.CallerOf(ctx)
	ctrl := d.deps.Control
	if caller.Kind != "device" || caller.CredentialID == "" || caller.Issuer == "" || id == "" || ctrl.Credentials == nil {
		return errStaleConnection
	}
	op, err := d.ConnectionOperation(ctx, operation)
	if err != nil || op.State != "registered" {
		return errStaleConnection
	}
	grants, err := ctrl.Credentials.ScopedCredentials(ctx, extwire.A2ALeasePrefix+op.PeerID)
	if err != nil || grants.Issuer != caller.Issuer || !slices.ContainsFunc(grants.Matches, func(m bus.CredentialMatch) bool { return m.ID == id && !m.CreatedAt.Before(op.UpdatedAt) }) {
		return errStaleConnection
	}
	st, err := d.store()
	if err != nil {
		return err
	}
	return st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		p, found, err := tx.Peer(op.PeerID)
		if err != nil || !found || p.Enabled || p.IdentityGeneration != op.Generation || p.ConfigVersion != op.ConfigVersion+1 {
			return errStaleConnection
		}
		a, err := tx.Identity(p.ID, op.Generation)
		if err != nil || a.Issuer != caller.Issuer || a.ManagerID != grants.ManagerID {
			return errStaleConnection
		}
		ok, err := tx.AttachGrant(op, caller.CredentialID, id, d.now())
		if err != nil || !ok {
			return errStaleConnection
		}
		p.Enabled, p.UpdatedAt = true, d.now()
		ok, err = tx.ReplacePeer(p)
		if err != nil || !ok {
			return errStaleConnection
		}
		return nil
	})
}

type watchStore interface {
	DueConnections(context.Context, time.Time) ([]managerstore.ConnectionWatch, error)
	DeliveredConnection(context.Context, string) error
}

// ObserveConnections is invoked only by the local conditions engine. No model probe can select this source.
func (d *Domain) ObserveConnections(ctx context.Context) error {
	st, err := d.store()
	if err != nil {
		return err
	}
	store, ok := st.(watchStore)
	if !ok {
		return nil
	}
	due, err := store.DueConnections(ctx, d.now())
	if err != nil {
		return err
	}
	for _, w := range due {
		row, _, err := d.deps.Control.Current(ctx, w.Machine, w.Session)
		if err != nil {
			continue
		} // A temporarily unavailable node has not disowned this wake.
		if instance(row) == w.Instance {
			if row.Status == proto.StatusWorking {
				continue
			}
			id := "watch_" + w.Operation
			msg := prompts.RenderConditionWake(prompts.ConditionWake{ID: id, State: w.Result, Connection: true})
			if err := d.router().SendConversation(ctx, w.Machine, w.Session, msg, id); err != nil {
				continue
			}
		}
		if err := store.DeliveredConnection(ctx, w.Operation); err != nil {
			return err
		}
	}
	return nil
}
