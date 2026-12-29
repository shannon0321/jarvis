package peera2a

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/a2aengine"
	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

const (
	maxKeyLen          = 200
	maxInstruction     = 12000
	maxInputBytes      = 32 << 10
	maxSummaryRunes    = 4000
	maxErrorRunes      = 1000
	maxOutputBytes     = 64 << 10
	defaultPerHour     = 30
	perMinute          = 6
	maxPostAttempts    = 6
	postingHold        = 2 * postTimeout
	firstAttemptWithin = 10 * time.Second
)

// RuleCredential and RulePath are the policy rules of a task the outbound red line blocked.
const (
	RuleCredential = a2aengine.RuleCredential
	RulePath       = a2aengine.RulePath
)

// checkRef validates a callback ref and fills the one the origin implies when the request names none: the calling
// Agent's to-do, else its conversation, else the main conversation.
func checkRef(ref *CallbackRef, o Origin) (CallbackRef, error) {
	if ref == nil || ref.Kind == "" && ref.ID == "" {
		switch {
		case o.TodoID != "":
			return CallbackRef{RefTodo, o.TodoID}, nil
		case o.SessionID != "":
			return CallbackRef{RefConversation, o.MachineID + "/" + o.SessionID}, nil
		}
		return CallbackRef{RefConversation, MainConversation}, nil
	}
	r := CallbackRef{Kind: ref.Kind, ID: strings.TrimSpace(ref.ID)}
	if !slices.Contains(RefKinds, r.Kind) {
		return r, badRequest("callback_ref.kind must be todo, decision, inbox or conversation")
	}
	if r.ID == "" || len(r.ID) > 512 || hasControl(r.ID) {
		return r, badRequest("callback_ref.id names the " + r.Kind + ": 1-512 characters")
	}
	if r.Kind == RefConversation && r.ID != MainConversation && !strings.Contains(r.ID, "/") {
		if o.MachineID == "" {
			return r, badRequest(`callback_ref.id of a conversation is "main" or "<machine_id>/<session_id>"`)
		}
		r.ID = o.MachineID + "/" + r.ID
	}
	return r, nil
}

// normalize checks a delegation and fills its defaults.
func normalize(req DelegateRequest, o Origin) (DelegateRequest, CallbackRef, error) {
	if !ValidPeerID(req.PeerID) {
		return req, CallbackRef{}, badRequest("peer_id must name a registered peer")
	}
	if req.Intent == "" {
		req.Intent = IntentCustom
	}
	if !slices.Contains(Intents, req.Intent) {
		return req, CallbackRef{}, badRequest("intent must be one of " + strings.Join(Intents, ", "))
	}
	req.Instruction = strings.TrimSpace(strings.ReplaceAll(req.Instruction, "\r\n", "\n"))
	if req.Instruction == "" || utf8.RuneCountInString(req.Instruction) > maxInstruction || strings.ContainsRune(req.Instruction, 0) {
		return req, CallbackRef{}, badRequest("instruction (the text) is required: at most 12000 characters")
	}
	input := bytes.TrimSpace(req.Input)
	if len(input) == 0 || string(input) == "null" {
		input = []byte("{}")
	}
	var obj map[string]any
	if input[0] != '{' || json.Unmarshal(input, &obj) != nil {
		return req, CallbackRef{}, badRequest("input must be a JSON object")
	}
	var b bytes.Buffer
	_ = json.Compact(&b, input)
	if b.Len() > maxInputBytes {
		return req, CallbackRef{}, badRequest("input must be at most 32 KiB")
	}
	req.Input = b.Bytes()
	if h := req.SkillHint; len(h) > 128 || hasControl(h) || strings.ContainsAny(h, " #") {
		return req, CallbackRef{}, badRequest("skill_hint must be a skill id of the peer's card")
	}
	if k := req.IdempotencyKey; len(k) > maxKeyLen || hasControl(k) {
		return req, CallbackRef{}, badRequest("idempotency_key must be at most 200 characters without control characters")
	}
	ref, err := checkRef(req.CallbackRef, o)
	return req, ref, err
}

func requestHash(req DelegateRequest, ref CallbackRef) string {
	parts := []any{req.PeerID, req.Intent, req.Instruction, req.Input, ref}
	if req.SkillHint != "" { // only then: the hash of a request made before skills stays as it was
		parts = append(parts, req.SkillHint)
	}
	sum := sha256.Sum256(mustJSON(parts))
	return hex.EncodeToString(sum[:])
}

// DefaultKey is a delegation's idempotency key when the caller gave none: the same caller asking the same peer the
// same thing gets the one task.
func DefaultKey(o Origin, req DelegateRequest) string {
	parts := []any{o.MachineID, o.SessionID, req.PeerID, req.Intent, strings.TrimSpace(req.Instruction),
		bytes.TrimSpace(req.Input), req.CallbackRef}
	if req.SkillHint != "" {
		parts = append(parts, req.SkillHint)
	}
	sum := sha256.Sum256(mustJSON(parts))
	return "a2a:" + hex.EncodeToString(sum[:16])
}

// Delegation is a delegated task and whether its key found one made before.
type Delegation struct {
	Task      Task `json:"task"`
	Duplicate bool `json:"duplicate"`
}

// Delegate stores a task for a peer and makes its first post within a few seconds. A request the red line refuses is
// stored as blocked_dlp and never leaves; a repeated key answers the task made before, which is not posted again.
func (d *Domain) Delegate(ctx context.Context, o Origin, req DelegateRequest) (Delegation, error) {
	req, ref, err := normalize(req, o)
	if err != nil {
		return Delegation{}, err
	}
	if req.IdempotencyKey == "" {
		req.IdempotencyKey = DefaultKey(o, req)
	}
	st, err := d.store()
	if err != nil {
		return Delegation{}, err
	}
	hash := requestHash(req, ref)
	if d.deps.Hooks != nil {
		// A2ASend judges the words outside a transaction, once: a task made before is answered as it is, and one that
		// cannot be made is refused unjudged.
		var made bool
		if err := st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
			_, peer, found, err := delegable(tx, req, hash)
			if made = found; err != nil || found {
				return err
			}
			return d.withinBudget(tx, peer, d.now())
		}); err != nil {
			return Delegation{}, err
		}
		if !made {
			if req.Instruction, err = d.judgeSend(ctx, o, req); err != nil {
				return Delegation{}, err
			}
		}
	}
	now := d.now() // after the rules: a card can wait long
	var row managerstore.PeerTask
	var peerRow managerstore.A2APeer
	var dup bool
	err = st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		existing, peer, found, err := delegable(tx, req, hash)
		if err != nil {
			return err
		}
		if found {
			row, dup = existing, true
			return nil
		}
		peerRow = peer
		id := assistantwire.PeerTaskPrefix + d.random(12)
		contextID := ""
		if leased(peer.Binding) {
			contextID = id // a pulled task's context is Persona's own
		}
		msg := a2aengine.UserMessage("msg_"+d.random(8), contextID, "", req.Instruction, req.Input, req.SkillHint)
		row = managerstore.PeerTask{IdentityGeneration: peer.IdentityGeneration, ID: id, IdempotencyKey: req.IdempotencyKey, Epoch: 1,
			PeerID: peer.ID, Intent: req.Intent, Instruction: req.Instruction, Input: req.Input,
			Constraints: mustJSON(Constraints{AutonomousSend: true}), RequestSHA256: hash, CallbackKind: ref.Kind,
			CallbackID: ref.ID, OriginKind: o.Kind, MachineID: o.MachineID, SessionID: o.SessionID, State: StatePending,
			Output: json.RawMessage("{}"), NextAttemptAt: &now, CreatedAt: now, UpdatedAt: now, Binding: bindingOf(peer),
			ContextID: contextID, SkillHint: req.SkillHint, Messages: mustJSON([]a2awire.Message{msg})}
		if leased(peer.Binding) {
			row.NextAttemptAt = nil // never posted: the agent pulls it
		}
		// The outbound red line (G4): every part of the message, credentials and private paths alike.
		if rule := a2aengine.Guard(msg); rule != "" {
			row.State, row.PolicyRule, row.NextAttemptAt, row.FinishedAt = StateBlockedDLP, rule, nil, &now
			row.Error = (&a2aengine.BlockedError{Rule: rule}).Error()
			if err := tx.InsertTask(row); err != nil {
				return err
			}
			return tx.AddEvent(managerstore.PeerTaskEvent{TaskID: row.ID, Source: "persona", State: row.State, Error: row.Error, At: now})
		}
		if err := d.withinBudget(tx, peer, now); err != nil {
			return err
		}
		if err := tx.InsertTask(row); err != nil {
			return err
		}
		return tx.AddEvent(managerstore.PeerTaskEvent{TaskID: row.ID, Source: "persona", State: row.State, At: now})
	})
	if err != nil {
		return Delegation{}, err
	}
	if dup {
		return Delegation{Task: toTask(row), Duplicate: true}, nil
	}
	d.changed(ctx, row)
	switch env := d.envelope(row, peerRow); {
	case row.State == StateBlockedDLP:
		_, _ = d.engine.DispatchWith(ctx, leaseBinding{d}, env) // refused again by the red line: audited, never sent
	case leased(row.Binding):
		if _, err := d.engine.Dispatch(ctx, env); err != nil {
			d.logf("a2a: queue %s: %v", row.ID, err)
		}
	}
	if ref.Kind == RefInbox && d.deps.Inbox != nil && row.State != StateBlockedDLP {
		if err := d.deps.Inbox.LinkA2A(context.WithoutCancel(ctx), ref.ID, row.ID, row.State, "", ""); err != nil {
			d.logf("a2a: link inbox item %s to %s: %v", ref.ID, row.ID, err)
		}
	}
	if row.State == StatePending && !leased(row.Binding) {
		attempt, cancel := context.WithTimeout(context.WithoutCancel(ctx), firstAttemptWithin+postTimeout)
		d.post(attempt, row.ID)
		cancel()
		if latest, found, err := st.PeerTask(ctx, row.ID); err == nil && found {
			row = latest
		}
	}
	return Delegation{Task: toTask(row)}, nil
}

// delegable is the task made before under req's idempotency key (found), else the peer a new one may go to.
func delegable(tx *managerstore.PeerA2ATx, req DelegateRequest, hash string) (existing managerstore.PeerTask, peer managerstore.A2APeer, found bool, err error) {
	if existing, found, err = tx.TaskByIdempotencyKey(req.IdempotencyKey); err != nil {
		return
	}
	if found {
		if existing.RequestSHA256 != hash {
			err = newError(http.StatusConflict, CodeIdempotencyConflict, "idempotency_key was used for a different request")
			return
		}
		_, err = taskPeer(tx, existing)
		return
	}
	peer, known, err := tx.Peer(req.PeerID)
	switch {
	case err != nil:
	case !known:
		err = errPeerUnknown
	case !peer.Enabled:
		err = newError(http.StatusConflict, CodePeerDisabled, "the owner disabled peer "+peer.ID)
	case standard(peer.Binding) && peer.ReviewState != ReviewApproved:
		err = errCardReview
	case leased(peer.Binding):
		a, identityErr := tx.Identity(peer.ID, peer.IdentityGeneration)
		if err = identityErr; err == nil && (a.RevokedAt != nil || a.CredentialID != "" && a.VerifiedAt == nil) {
			err = newError(http.StatusConflict, CodePeerDisabled, "the agent has not connected yet")
		}
	}
	if err == nil {
		err = checkSkill(peer, req.SkillHint)
	}
	return
}

// withinBudget refuses a task over the peer's sliding windows: its hourly budget, and a few a minute.
func (d *Domain) withinBudget(tx *managerstore.PeerA2ATx, p managerstore.A2APeer, now time.Time) error {
	hourly := cmp.Or(p.MaxPerHour, defaultPerHour)
	for _, w := range []struct {
		span  time.Duration
		limit int
		name  string
	}{{time.Minute, min(perMinute, hourly), "minute"}, {time.Hour, hourly, "hour"}} {
		n, err := tx.CountPeerTasksSince(p.ID, now.Add(-w.span))
		if err != nil {
			return err
		}
		if n >= w.limit {
			return newError(http.StatusTooManyRequests, CodeRateLimited,
				fmt.Sprintf("peer %s already has %d tasks in the last %s (its limit); wait before delegating again", p.ID, n, w.name))
		}
	}
	return nil
}

// claim takes a pending task's next post: it counts the attempt and holds the task from the sweep while the post is
// under way. ok is false when the task is not due or someone else posts it.
func (d *Domain) claim(ctx context.Context, st Store, id string) (managerstore.PeerTask, managerstore.A2APeer, bool, error) {
	d.mu.Lock()
	if d.posting[id] {
		d.mu.Unlock()
		return managerstore.PeerTask{}, managerstore.A2APeer{}, false, nil
	}
	d.posting[id] = true
	d.mu.Unlock()
	now := d.now()
	var row managerstore.PeerTask
	var peer managerstore.A2APeer
	ok := false
	err := st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		r, found, err := tx.Task(id)
		if err != nil || !found || r.State != StatePending || r.NextAttemptAt == nil || r.NextAttemptAt.After(now) {
			return err
		}
		p, found, err := tx.Peer(r.PeerID)
		if err != nil {
			return err
		}
		hold := now.Add(postingHold)
		r.Attempt, r.NextAttemptAt, r.UpdatedAt = r.Attempt+1, &hold, now
		if !found || !p.Enabled || p.IdentityGeneration != r.IdentityGeneration {
			r.State, r.NextAttemptAt, r.FinishedAt, r.Epoch = StateFailed, nil, &now, r.Epoch+1
			r.Error = "the peer is no longer registered or the owner disabled it"
			if err := tx.AddEvent(managerstore.PeerTaskEvent{TaskID: r.ID, Source: "persona", State: r.State, Error: r.Error, At: now}); err != nil {
				return err
			}
		} else {
			ok = true
		}
		row, peer = r, p
		return tx.UpdateTask(r)
	})
	if err != nil || !ok {
		d.release(id)
		if err == nil && row.ID != "" && row.State == StateFailed {
			d.changed(ctx, row)
			d.route(ctx, row)
		}
	}
	return row, peer, ok, err
}

func (d *Domain) release(id string) {
	d.mu.Lock()
	delete(d.posting, id)
	d.mu.Unlock()
}

// callbackURL is where the peer reports on task id.
func (d *Domain) callbackURL(ctx context.Context, id string) string {
	base := ""
	if d.deps.HubBase != nil {
		base = strings.TrimRight(strings.TrimSpace(d.deps.HubBase(ctx)), "/")
	}
	return base + assistantwire.A2ACallbackPath + id
}

// post makes one attempt to hand task id to its peer, and records what the peer answered.
func (d *Domain) post(ctx context.Context, id string) {
	st, err := d.store()
	if err != nil {
		return
	}
	r, peer, ok, err := d.claim(ctx, st, id)
	if err != nil {
		d.logf("a2a: claim %s: %v", id, err)
	}
	if !ok {
		return
	}
	defer d.release(id)
	if _, err := d.engine.Dispatch(withClaim(ctx, r, peer), d.envelope(r, peer)); err != nil {
		var blocked *a2aengine.BlockedError
		if errors.As(err, &blocked) {
			d.answer(ctx, st, r.ID, maxPostAttempts, http.StatusUnprocessableEntity, nil, 0, err)
			return
		}
		d.logf("a2a: post %s: %v", r.ID, err)
	}
}

// pushTask is persona-push-v1's post: the original envelope to the peer's endpoint, and what it answered.
func (d *Domain) pushTask(ctx context.Context, r managerstore.PeerTask, peer managerstore.A2APeer) a2aengine.Outcome {
	st, err := d.store()
	if err != nil {
		return a2aengine.Outcome{State: "failed", Detail: err.Error()}
	}
	t := toTask(r)
	env := Envelope{Protocol: Protocol, TaskID: r.ID, PeerID: r.PeerID, IdempotencyKey: r.IdempotencyKey, Intent: r.Intent,
		Instruction: r.Instruction, Input: t.Input, Constraints: t.Constraints,
		Callback: EnvelopeReturn{URL: d.callbackURL(ctx, r.ID), Ref: t.CallbackRef}, CreatedAt: r.CreatedAt.Format(time.RFC3339)}
	if err := activeConnection(ctx, st, peer); err != nil {
		d.answer(ctx, st, r.ID, r.Attempt, http.StatusConflict, nil, 0, err)
		return a2aengine.Outcome{State: "failed", TaskID: r.ID, Detail: err.Error()}
	}
	status, body, retryAfter, postErr := d.send(ctx, peer, env)
	d.answer(ctx, st, r.ID, r.Attempt, status, body, retryAfter, postErr)
	return a2aengine.Outcome{State: "posted", TaskID: r.ID, Detail: strconv.Itoa(status)}
}

func (d *Domain) send(ctx context.Context, peer managerstore.A2APeer, env Envelope) (int, []byte, time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, postTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, peer.EndpointURL, bytes.NewReader(mustJSON(env)))
	if err != nil {
		return 0, nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Idempotency-Key", env.IdempotencyKey)
	if err := d.authorize(req, peer); err != nil {
		return 0, nil, 0, err
	}
	client := d.http
	if decodeV1(peer).Managed {
		client = d.rpcClient(peer.EgressPolicy)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, 0, errors.New("the peer did not answer")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxBodyRead))
	var after time.Duration
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
		after = min(time.Duration(s)*time.Second, time.Hour)
	}
	return resp.StatusCode, body, after, nil
}

// backoff is the wait before post attempt n+1: 30 s, 1, 2, 4, 8 minutes.
func backoff(attempt int64) time.Duration {
	gap := 30 * time.Second
	for i := int64(1); i < attempt; i++ {
		gap *= 2
	}
	return min(gap, time.Hour)
}

func retryable(status int) bool {
	return status == 0 || status == http.StatusRequestTimeout || status == http.StatusTooEarly ||
		status == http.StatusTooManyRequests || status >= 500
}

// answer records how one post went: the peer's report on 200, accepted on 202 (or any other 2xx), a retry later on
// no answer, a timeout, 429 or 5xx, and failed on any other refusal or after the last attempt.
func (d *Domain) answer(ctx context.Context, st Store, id string, attempt int64, status int, body []byte, after time.Duration, postErr error) {
	rep := Report{State: StateAccepted}
	switch {
	case status >= 200 && status < 300:
		var got Report
		if json.Unmarshal(body, &got) == nil {
			if status == http.StatusOK && (routable(got.State) || got.State == StateAccepted) {
				rep = got
			} else {
				rep.ExternalTaskID = got.ExternalTaskID
			}
		}
	case retryable(status):
		rep.State = StatePending
		rep.Error = cmp.Or(errText(postErr), fmt.Sprintf("the peer answered HTTP %d", status))
	default:
		rep.State = StateFailed
		rep.Error = fmt.Sprintf("the peer refused the task: HTTP %d %s", status, peerError(body))
	}
	if rep.State == StatePending && attempt >= maxPostAttempts {
		rep.State, rep.Error = StateFailed, "the peer could not be reached after "+strconv.FormatInt(attempt, 10)+" attempts: "+rep.Error
	}
	now := d.now()
	var row managerstore.PeerTask
	err := st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		r, found, err := tx.Task(id)
		if err != nil || !found {
			return err
		}
		if r.State != StatePending { // a callback came first: it is the newer word
			return nil
		}
		if rep.State == StatePending {
			next := now.Add(cmp.Or(after, backoff(attempt)))
			r.NextAttemptAt, r.Error, r.UpdatedAt = &next, clip(rep.Error, maxErrorRunes), now
			row = r
			if err := tx.AddEvent(managerstore.PeerTaskEvent{TaskID: r.ID, Source: "dispatch", State: r.State, Error: r.Error, HTTPStatus: status, At: now}); err != nil {
				return err
			}
			return tx.UpdateTask(r)
		}
		if err := setState(&r, rep, now); err != nil {
			return err
		}
		row = r
		if err := tx.AddEvent(managerstore.PeerTaskEvent{TaskID: r.ID, Source: "dispatch", State: r.State, Summary: clip(r.Summary, 300),
			Error: r.Error, HTTPStatus: status, At: now}); err != nil {
			return err
		}
		return tx.UpdateTask(r)
	})
	if err != nil {
		d.logf("a2a: record the answer to %s: %v", id, err)
		return
	}
	if row.ID != "" {
		d.changed(ctx, row)
		d.route(ctx, row)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// peerError is the error a refusing peer gave, on one line.
func peerError(body []byte) string {
	var r Report
	if json.Unmarshal(body, &r) == nil && r.Error != "" {
		return clip(strings.Join(strings.Fields(r.Error), " "), 200)
	}
	return ""
}

// setState moves a task to the state a report gives, with what it says.
func setState(r *managerstore.PeerTask, rep Report, now time.Time) error {
	if !CanTransition(r.State, rep.State) {
		return newError(http.StatusConflict, CodeWrongState, "a task in state "+r.State+" cannot become "+rep.State)
	}
	r.State, r.Epoch, r.UpdatedAt, r.NextAttemptAt = rep.State, r.Epoch+1, now, nil
	r.Summary, r.Error = clip(strings.TrimSpace(rep.Summary), maxSummaryRunes), clip(strings.TrimSpace(rep.Error), maxErrorRunes)
	if out := bytes.TrimSpace(rep.Output); len(out) > 0 && out[0] == '{' && json.Valid(out) && len(out) <= maxOutputBytes {
		var b bytes.Buffer
		_ = json.Compact(&b, out)
		r.Output = b.Bytes()
	}
	if rep.ExternalTaskID != "" && len(rep.ExternalTaskID) <= 256 && !hasControl(rep.ExternalTaskID) {
		r.ExternalTaskID = rep.ExternalTaskID
	}
	if Final(r.State) {
		r.FinishedAt = &now
	}
	return nil
}
