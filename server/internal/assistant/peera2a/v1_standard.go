package peera2a

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2acard"
	"github.com/shannon0321/jarvis/server/internal/a2aclient"
	"github.com/shannon0321/jarvis/server/internal/a2aengine"
	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// A task to a standard agent: SendMessage to its approved interface (SendStreamingMessage when the card says it
// streams, read until the task ends, waits for input or the post's time is up), then GetTask polls with a growing
// gap while the agent works; Persona opens no webhook. An agent waiting for input is answered with a2a_send to the
// task (the same task and context); a task is withdrawn with CancelTask. What the agent says is cleaned of control,
// bidi and zero-width characters before it is kept.

const (
	maxArtifacts      = 64
	maxArtifactBytes  = 256 << 10
	maxTaskArtifacts  = 4 << 20
	maxWorkingFor     = 7 * 24 * time.Hour
	acceptedOutModes  = "text/plain,application/json"
	sourceStandard    = "dispatch"
	sourcePoll        = "poll"
	sourceLeaseReport = "lease"
)

// stateOf maps an A2A task state onto Persona's task states.
func stateOf(s a2awire.TaskState) string {
	switch s {
	case a2awire.TaskStateCompleted:
		return StateCompleted
	case a2awire.TaskStateFailed, a2awire.TaskStateRejected:
		return StateFailed
	case a2awire.TaskStateCanceled:
		return StateCancelled
	case a2awire.TaskStateInputRequired, a2awire.TaskStateAuthRequired:
		return StateNeedsInput
	}
	return StateAccepted
}

// result is what an agent answered: a task (with the artifacts streamed so far) or a direct message.
type result struct {
	Task      *a2awire.Task
	Message   *a2awire.Message
	Artifacts []a2awire.Artifact
	Append    bool
}

// fold adds one stream event to a result.
func (r *result) fold(ev a2awire.StreamResponse) {
	switch {
	case ev.Task != nil:
		t := *ev.Task
		r.Task = &t
		r.Artifacts = append(r.Artifacts, t.Artifacts...)
	case ev.Message != nil:
		m := *ev.Message
		r.Message = &m
	case ev.StatusUpdate != nil:
		if r.Task == nil {
			r.Task = &a2awire.Task{ID: ev.StatusUpdate.TaskID, ContextID: ev.StatusUpdate.ContextID}
		}
		r.Task.Status = ev.StatusUpdate.Status
	case ev.ArtifactUpdate != nil:
		if r.Task == nil {
			r.Task = &a2awire.Task{ID: ev.ArtifactUpdate.TaskID, ContextID: ev.ArtifactUpdate.ContextID,
				Status: a2awire.TaskStatusSnapshot{State: a2awire.TaskStateWorking}}
		}
		a := ev.ArtifactUpdate.Artifact
		if ev.ArtifactUpdate.Append {
			for i := len(r.Artifacts) - 1; i >= 0; i-- {
				if r.Artifacts[i].ArtifactID == a.ArtifactID {
					r.Artifacts[i].Parts = append(r.Artifacts[i].Parts, a.Parts...)
					return
				}
			}
		}
		r.Artifacts = append(r.Artifacts, a)
	}
}

func (r *result) done() bool {
	return r.Message != nil || r.Task != nil && (r.Task.Status.State.Terminal() || r.Task.Status.State.Interrupted())
}

// exchange sends msg to a standard peer and reads its answer.
func (d *Domain) exchange(ctx context.Context, p managerstore.A2APeer, msg a2awire.Message) (result, error) {
	c, err := d.clientFor(ctx, p)
	if err != nil {
		return result{}, err
	}
	v := decodeV1(p)
	req := a2awire.SendMessageRequest{Tenant: v.Tenant, Message: msg, Configuration: &a2awire.SendMessageConfiguration{
		AcceptedOutputModes: strings.Split(acceptedOutModes, ","), ReturnImmediately: !v.Streaming}}
	ctx, cancel := context.WithTimeout(ctx, postTimeout)
	defer cancel()
	var res result
	if v.Streaming {
		err = c.SendStreamingMessage(ctx, req, func(ev a2awire.StreamResponse) bool {
			res.fold(ev)
			return !res.done()
		})
		if err != nil && res.Task != nil && res.Task.ID != "" && ctx.Err() != nil {
			err = nil // the stream outlived the post: the task is the agent's now, and polled
		}
		return res, err
	}
	resp, err := c.SendMessage(ctx, req)
	if err != nil {
		return result{}, err
	}
	res.Task, res.Message = resp.Task, resp.Message
	if res.Task != nil {
		res.Artifacts = res.Task.Artifacts
	}
	return res, nil
}

// sendStandard is a claimed task's post to a standard peer.
func (d *Domain) sendStandard(ctx context.Context, r managerstore.PeerTask, p managerstore.A2APeer, msg a2awire.Message) a2aengine.Outcome {
	st, err := d.store()
	if err != nil {
		return a2aengine.Outcome{State: "failed", Detail: err.Error()}
	}
	if p.ReviewState != ReviewApproved {
		d.recordStandard(ctx, st, r.ID, r.Attempt, sourceStandard, result{}, errCardReview)
		return a2aengine.Outcome{State: "held", TaskID: r.ID, Detail: CodeCardReview}
	}
	res, err := d.exchange(ctx, p, msg)
	state := d.recordStandard(ctx, st, r.ID, r.Attempt, sourceStandard, res, err)
	return a2aengine.Outcome{State: state, TaskID: r.ID}
}

// retryableErr: an error worth trying again later.
func retryableErr(err error) bool {
	var e *Error
	if errors.As(err, &e) {
		return e.Code == CodeCardReview || e.Status >= 500
	}
	return a2aclient.Retryable(err)
}

// recordStandard records what a standard peer answered a post, a poll or a reply: the task's new state, its
// artifacts, or the error (tried again later while it may pass). It answers the task's state.
func (d *Domain) recordStandard(ctx context.Context, st Store, id string, attempt int64, source string, res result, callErr error) string {
	now := d.now()
	var row managerstore.PeerTask
	touched := false
	err := st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		r, found, err := tx.Task(id)
		if err != nil || !found || Final(r.State) {
			row = r
			return err
		}
		touched = true
		if callErr != nil {
			return d.standardFailed(tx, &r, &row, attempt, source, callErr, now)
		}
		if res.Task == nil && res.Message == nil {
			return d.standardFailed(tx, &r, &row, attempt, source, errors.New("the agent answered neither a task nor a message"), now)
		}
		status := a2awire.TaskStatusSnapshot{State: a2awire.TaskStateCompleted, Message: res.Message}
		if res.Task != nil {
			if res.Task.ID != "" && len(res.Task.ID) <= 256 && !hasControl(res.Task.ID) {
				r.ExternalTaskID = res.Task.ID
			}
			if c := res.Task.ContextID; c != "" && len(c) <= 256 && !hasControl(c) {
				r.ContextID = c
			}
			status = res.Task.Status
		}
		if err := d.applyA2A(tx, &r, status, res.Artifacts, false, source, now); err != nil {
			return err
		}
		if r.State == StateAccepted {
			next := now.Add(a2aclient.NextPoll(int(r.Attempt)))
			r.NextAttemptAt = &next
		}
		row = r
		return tx.UpdateTask(r)
	})
	if err != nil {
		d.logf("a2a: record the answer to %s: %v", id, err)
		return ""
	}
	if touched {
		d.changed(ctx, row)
		d.route(ctx, row)
	}
	return row.State
}

// standardFailed records a failed call: a post tried again with backoff, a poll later, or the task failed.
func (d *Domain) standardFailed(tx *managerstore.PeerA2ATx, r, row *managerstore.PeerTask, attempt int64, source string, callErr error, now time.Time) error {
	msg := clip(a2acard.CleanText(callErr.Error()), maxErrorRunes)
	var rpc *a2aclient.RPCError
	status := 0
	if errors.As(callErr, &rpc) {
		status = rpc.HTTPStatus
	}
	switch {
	case r.State == StatePending && retryableErr(callErr) && attempt < maxPostAttempts:
		next := now.Add(backoff(attempt))
		r.NextAttemptAt, r.Error, r.UpdatedAt = &next, msg, now
	case r.State == StateAccepted && retryableErr(callErr) && now.Sub(r.CreatedAt) < maxWorkingFor:
		r.Attempt++
		next := now.Add(a2aclient.NextPoll(int(r.Attempt)))
		r.NextAttemptAt, r.Error, r.UpdatedAt = &next, msg, now
	default:
		if err := setState(r, Report{State: StateFailed, Error: msg}, now); err != nil {
			return err
		}
	}
	*row = *r
	if err := tx.AddEvent(managerstore.PeerTaskEvent{TaskID: r.ID, Source: source, State: r.State, Error: r.Error,
		HTTPStatus: status, At: now}); err != nil {
		return err
	}
	return tx.UpdateTask(*r)
}

// applyA2A moves a task to what an A2A status says, keeps the agent's words and its artifacts.
func (d *Domain) applyA2A(tx *managerstore.PeerA2ATx, r *managerstore.PeerTask, status a2awire.TaskStatusSnapshot, artifacts []a2awire.Artifact,
	appendParts bool, source string, now time.Time) error {
	if !status.State.Known() || status.State == a2awire.TaskStateUnspecified {
		status.State = a2awire.TaskStateWorking
	}
	words := ""
	if status.Message != nil {
		words = a2acard.CleanText(a2aengine.PartsText(status.Message.Parts))
	}
	for _, a := range artifacts {
		if err := d.keepArtifact(tx, r.ID, a, appendParts, now); err != nil {
			return err
		}
	}
	next := stateOf(status.State)
	if words == "" && next == StateCompleted {
		words = artifactText(artifacts)
	}
	rep := Report{State: next, Summary: words}
	if next == StateFailed || next == StateCancelled {
		rep.Summary, rep.Error = "", cmpOr(words, string(status.State))
	}
	changed := r.State != next || r.A2AState != string(status.State)
	r.A2AState = string(status.State)
	if !changed && words == r.Summary {
		r.UpdatedAt = now
		return nil
	}
	if err := setState(r, rep, now); err != nil {
		return err
	}
	return tx.AddEvent(managerstore.PeerTaskEvent{TaskID: r.ID, Source: source, State: r.State, Summary: clip(r.Summary, 300),
		Error: r.Error, At: now})
}

// keepArtifact stores an artifact, its text cleaned, within the bounds of a task.
func (d *Domain) keepArtifact(tx *managerstore.PeerA2ATx, taskID string, a a2awire.Artifact, appendParts bool, now time.Time) error {
	if a.ArtifactID == "" || len(a.ArtifactID) > 128 || hasControl(a.ArtifactID) || strings.Contains(a.ArtifactID, "#") {
		return badRequest("an artifact needs an artifactId of at most 128 characters")
	}
	parts := cleanParts(a.Parts)
	if appendParts {
		if old, found, err := tx.Artifact(taskID, a.ArtifactID); err != nil {
			return err
		} else if found {
			var prev []a2awire.Part
			_ = json.Unmarshal(old.Parts, &prev)
			parts = append(prev, parts...)
		}
	}
	raw := mustJSON(parts)
	if len(raw) > maxArtifactBytes {
		return newError(http.StatusRequestEntityTooLarge, CodeInvalid, "an artifact holds at most 256 KiB")
	}
	total, err := tx.ArtifactTotal(taskID)
	if err != nil {
		return err
	}
	if total+len(raw) > maxTaskArtifacts {
		return newError(http.StatusRequestEntityTooLarge, CodeInvalid, "a task's artifacts hold at most 4 MiB")
	}
	return tx.PutArtifact(managerstore.PeerArtifact{TaskID: taskID, ArtifactID: a.ArtifactID,
		Name: clip(a2acard.CleanText(a.Name), 200), Description: clip(a2acard.CleanText(a.Description), 1000),
		Parts: raw, Bytes: len(raw), UpdatedAt: now})
}

// cleanParts cleans the text an agent wrote; data, URLs and bytes stay as they are.
func cleanParts(parts []a2awire.Part) []a2awire.Part {
	out := make([]a2awire.Part, 0, len(parts))
	for _, p := range parts {
		if p.Text != nil {
			t := a2acard.CleanText(*p.Text)
			p.Text = &t
		}
		p.Filename = a2acard.CleanText(p.Filename)
		out = append(out, p)
	}
	return out
}

func artifactText(artifacts []a2awire.Artifact) string {
	for _, a := range artifacts {
		if t := a2acard.CleanText(a2aengine.PartsText(a.Parts)); strings.TrimSpace(t) != "" {
			return t
		}
	}
	return ""
}

// poll reads a working standard task with GetTask.
func (d *Domain) poll(ctx context.Context, st Store, r managerstore.PeerTask) {
	d.mu.Lock()
	if d.posting[r.ID] {
		d.mu.Unlock()
		return
	}
	d.posting[r.ID] = true
	d.mu.Unlock()
	defer d.release(r.ID)
	p, found, err := st.A2APeer(ctx, r.PeerID)
	if err != nil {
		return
	}
	var res result
	switch {
	case !found || !p.Enabled || r.IdentityGeneration != p.IdentityGeneration:
		err = errors.New("the peer is no longer registered or the owner disabled it")
	case r.ExternalTaskID == "":
		err = errors.New("the agent gave no task id to follow")
	default:
		var c *a2aclient.Client
		if c, err = d.clientFor(ctx, p); err == nil {
			pctx, cancel := context.WithTimeout(ctx, postTimeout)
			var t a2awire.Task
			t, err = c.GetTask(pctx, r.ExternalTaskID, nil)
			cancel()
			if err == nil {
				res = result{Task: &t, Artifacts: t.Artifacts}
			}
		}
	}
	if err == nil && d.now().Sub(r.CreatedAt) > maxWorkingFor && !res.done() {
		err = fmt.Errorf("the agent did not finish within %s", maxWorkingFor)
	}
	d.bumpPoll(ctx, st, r.ID)
	d.recordStandard(ctx, st, r.ID, r.Attempt, sourcePoll, res, err)
}

// bumpPoll counts a poll, so the next one waits longer.
func (d *Domain) bumpPoll(ctx context.Context, st Store, id string) {
	_ = st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		r, found, err := tx.Task(id)
		if err != nil || !found || r.State != StateAccepted {
			return err
		}
		r.Attempt++
		return tx.UpdateTask(r)
	})
}

// Reply answers a task whose agent waits for input (a2a_send to its xa2a_ id): the same task and context, through
// the engine. A standard agent is sent the message at once; a pulling agent finds it on its next pull. persona-push-v1
// has no way to continue a task.
func (d *Domain) Reply(ctx context.Context, id, text string, input json.RawMessage) (Task, error) {
	st, err := d.store()
	if err != nil {
		return Task{}, err
	}
	r, found, err := st.PeerTask(ctx, id)
	if err != nil {
		return Task{}, err
	}
	if !found {
		return Task{}, errNotFound
	}
	if r.State != StateNeedsInput {
		return Task{}, newError(http.StatusConflict, CodeWrongState, "task "+id+" does not wait for input (it is "+r.State+")")
	}
	if !standard(r.Binding) && !leased(r.Binding) {
		return Task{}, newError(http.StatusConflict, CodeWrongState, "this peer's protocol cannot continue a task: delegate a new one")
	}
	text = strings.TrimSpace(text)
	if text == "" || len([]rune(text)) > maxInstruction {
		return Task{}, badRequest("text is required: at most 12000 characters")
	}
	p, found, err := st.A2APeer(ctx, r.PeerID)
	if err != nil {
		return Task{}, err
	}
	if !found || !p.Enabled || r.IdentityGeneration != p.IdentityGeneration {
		return Task{}, newError(http.StatusConflict, CodePeerDisabled, "the peer is no longer registered or the owner disabled it")
	}
	if standard(p.Binding) && p.ReviewState != ReviewApproved {
		return Task{}, errCardReview
	}
	msg := a2aengine.UserMessage("msg_"+d.random(8), r.ContextID, r.ExternalTaskID, text, bytes.TrimSpace(input), r.SkillHint)
	if leased(r.Binding) {
		msg.TaskID = r.ID
	}
	env := d.envelope(r, p)
	env.ID, env.Message = r.ID+"#reply-"+d.random(4), msg
	reply := a2aengine.BindingFunc{Kind: a2awire.Binding(bindingOf(p)), Fn: func(ctx context.Context, _ a2aengine.Envelope) (a2aengine.Outcome, error) {
		return d.deliverReply(ctx, st, r.ID, p, msg)
	}}
	if _, err := d.engine.DispatchWith(ctx, reply, env); err != nil {
		var blocked *a2aengine.BlockedError
		if errors.As(err, &blocked) {
			return Task{}, newError(http.StatusUnprocessableEntity, CodeInvalid, blocked.Error())
		}
		return Task{}, err
	}
	latest, _, err := st.PeerTask(ctx, r.ID)
	return toTask(latest), err
}

// deliverReply keeps the reply among the task's messages and hands it on.
func (d *Domain) deliverReply(ctx context.Context, st Store, id string, p managerstore.A2APeer, msg a2awire.Message) (a2aengine.Outcome, error) {
	now := d.now()
	var row managerstore.PeerTask
	err := st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		r, found, err := tx.Task(id)
		if err != nil || !found {
			return err
		}
		if err := current(tx, p); err != nil {
			return err
		}
		if r.IdentityGeneration != p.IdentityGeneration {
			return errStaleConnection
		}
		if r.State != StateNeedsInput {
			return newError(http.StatusConflict, CodeWrongState, "task "+id+" no longer waits for input")
		}
		r.Messages = mustJSON(append(messages(r), msg))
		r.UpdatedAt, r.Epoch, r.RoutedEpoch = now, r.Epoch+1, r.Epoch+1
		if leased(r.Binding) {
			r.State, r.LeaseExpiresAt, r.A2AState = StatePending, nil, string(a2awire.TaskStateSubmitted)
		}
		row = r
		if err := tx.AddEvent(managerstore.PeerTaskEvent{TaskID: r.ID, Source: "persona", State: r.State,
			Summary: clip(a2aengine.PartsText(msg.Parts), 300), At: now}); err != nil {
			return err
		}
		return tx.UpdateTask(r)
	})
	if err != nil {
		return a2aengine.Outcome{}, err
	}
	d.changed(ctx, row)
	if leased(row.Binding) {
		return a2aengine.Outcome{State: "queued", TaskID: id}, nil
	}
	res, callErr := d.exchange(ctx, p, msg)
	if callErr != nil {
		return a2aengine.Outcome{State: "failed", TaskID: id}, callErr
	}
	return a2aengine.Outcome{State: d.recordStandard(ctx, st, id, row.Attempt, sourceStandard, res, nil), TaskID: id}, nil
}

// cancelRemote asks a standard agent to stop a task (CancelTask); a task it cannot cancel any more is noted.
func (d *Domain) cancelRemote(ctx context.Context, st Store, r managerstore.PeerTask) string {
	if !standard(r.Binding) || r.ExternalTaskID == "" || Final(r.State) {
		return ""
	}
	p, found, err := st.A2APeer(ctx, r.PeerID)
	if err != nil || !found || p.IdentityGeneration != r.IdentityGeneration {
		return ""
	}
	c, err := d.clientFor(ctx, p)
	if err == nil {
		cctx, cancel := context.WithTimeout(ctx, postTimeout)
		_, err = c.CancelTask(cctx, r.ExternalTaskID)
		cancel()
	}
	switch {
	case err == nil:
		return "the agent cancelled it"
	case a2aclient.IsNotCancelable(err):
		return "the agent could not cancel it any more"
	}
	return "the agent was not reached: " + clip(a2acard.CleanText(err.Error()), 200)
}
