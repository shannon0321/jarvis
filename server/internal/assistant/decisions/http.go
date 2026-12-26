package decisions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const maxBody = 64 << 10

// personText are the refusals a person reads in the web app, by code; the others stay plain English for sources.
var personText = map[string]string{
	CodeNotFound:     "assistant-decisions.err_not_found",
	CodeNotPending:   "assistant-decisions.err_not_pending",
	CodeStateChanged: "assistant-decisions.err_state_changed",
	CodeUnavailable:  "assistant-decisions.err_unavailable",
}

// sourceRole: the owner, or a credential the hub let through on the route's scope (decisions.write).
func sourceRole(r *http.Request) bool {
	switch r.Header.Get(assistantwire.RoleHeader) {
	case "", "full", "scoped":
		return true
	}
	return false
}

// RegisterRoutes mounts the decisions' routes (assistantwire decisions.go) onto handle.
func (d *Domain) RegisterRoutes(handle func(string, http.HandlerFunc)) {
	guard := func(may func(*http.Request) bool, fn http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !may(r) {
				writeErr(w, newError(http.StatusForbidden, CodeForbidden, "this credential cannot do that with decisions"))
				return
			}
			if r.PathValue("source") == InternalSource { // Persona's own questions are raised only from inside (Ask)
				writeErr(w, newError(http.StatusForbidden, CodeForbidden, "the source "+InternalSource+" is reserved for Persona"))
				return
			}
			fn(w, r)
		}
	}
	handle(assistantwire.DecisionUpsertRoute, guard(sourceRole, func(w http.ResponseWriter, r *http.Request) {
		var in UpsertRequest
		if !decode(w, r, &in) {
			return
		}
		out, err := d.Upsert(r.Context(), r.PathValue("source"), r.PathValue("dedupe_key"), in)
		if err == nil && out.Created {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(out)
			return
		}
		reply(w, out, err)
	}))
	handle(assistantwire.DecisionWithdrawRoute, guard(sourceRole, func(w http.ResponseWriter, r *http.Request) {
		var in WithdrawRequest
		if !decode(w, r, &in) {
			return
		}
		out, err := d.Withdraw(r.Context(), r.PathValue("source"), r.PathValue("dedupe_key"), in)
		reply(w, out, err)
	}))
	handle(assistantwire.DecisionsListRoute, guard(assistantwire.FullRole, func(w http.ResponseWriter, r *http.Request) {
		list, err := d.List(r.Context())
		reply(w, map[string]any{"decisions": list}, err)
	}))
	handle(assistantwire.DecisionGetRoute, guard(assistantwire.FullRole, func(w http.ResponseWriter, r *http.Request) {
		out, err := d.Get(r.Context(), r.PathValue("id"))
		reply(w, out, err)
	}))
	handle(assistantwire.DecisionResolveRoute, guard(assistantwire.FullRole, func(w http.ResponseWriter, r *http.Request) {
		var in ResolveRequest
		if !decode(w, r, &in) {
			return
		}
		in.ID = r.PathValue("id")
		out, err := d.Resolve(r.Context(), in)
		reply(w, out, err)
	}))
	handle(assistantwire.DecisionClarifyRoute, guard(assistantwire.FullRole, func(w http.ResponseWriter, r *http.Request) {
		var in ClarifyRequest
		if !decode(w, r, &in) {
			return
		}
		in.ID = r.PathValue("id")
		out, err := d.Clarify(r.Context(), in)
		reply(w, out, err)
	}))
	handle(assistantwire.DecisionBatchRoute, guard(assistantwire.FullRole, func(w http.ResponseWriter, r *http.Request) {
		var in BatchRequest
		if !decode(w, r, &in) {
			return
		}
		out, err := d.Batch(r.Context(), in)
		reply(w, out, err)
	}))
}

func decode(w http.ResponseWriter, r *http.Request, out any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeErr(w, newError(http.StatusRequestEntityTooLarge, CodeInvalid, "request body exceeds 64 KiB"))
			return false
		}
		writeErr(w, invalid("invalid JSON request body: "+err.Error()))
		return false
	}
	if dec.Decode(new(any)) != io.EOF {
		writeErr(w, invalid("request body must contain a single JSON object"))
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}
	apierr.WriteJSON(w, v)
}

func writeErr(w http.ResponseWriter, err error) {
	var e *Error
	if !errors.As(err, &e) {
		apierr.Write(w, http.StatusInternalServerError, err)
		return
	}
	msg := e.Err
	if key, ok := personText[e.Code]; ok {
		msg = i18n.Err(key)
	}
	body := apierr.Body(e.Status, e.Code, msg)
	if e.Decision != nil {
		body["decision"] = e.Decision
	}
	apierr.WriteBody(w, e.Status, body)
}

// Tool runs decision_get or decision_complete (assistantwire.DecisionTools), or decision_request
// (assistantwire.DecisionRequestTools), for a conversation.
func (d *Domain) Tool(ctx context.Context, name string, args json.RawMessage) (proto.ToolResult, error) {
	var out any
	var err error
	switch name {
	case "decision_request":
		var in RequestArgs
		if err = strict(args, &in); err == nil {
			out, err = d.Request(ctx, in)
		}
	case "decision_get":
		var in struct {
			ID string `json:"id"`
		}
		if err = strict(args, &in); err == nil {
			out, err = d.Get(ctx, in.ID)
		}
	case "decision_complete":
		var in CompleteRequest
		if err = strict(args, &in); err == nil {
			out, err = d.Complete(ctx, in)
			var coded *Error
			if errors.As(err, &coded) && coded.Code == CodeNotExecuting {
				if cur, got := d.Get(ctx, in.ID); got == nil && cur.State == in.Outcome {
					return proto.TextResult("Already closed as "+cur.State+"; nothing to record.", false), nil
				}
			}
		}
	default:
		err = fmt.Errorf("unknown decisions tool %s", name)
	}
	if err != nil {
		return proto.TextResult(i18n.English(err), true), nil
	}
	raw, err := json.Marshal(out)
	return proto.TextResult(string(raw), false), err
}

func strict(raw json.RawMessage, out any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}
