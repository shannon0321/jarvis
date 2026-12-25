package devicewire

import (
	"context"
)

// Caller is installed only by the authenticated hub transport. A display name,
// native transcript role, or client-supplied header never establishes ownership.
type Caller struct {
	Kind         string `json:"kind"`
	Issuer       string `json:"issuer,omitempty"`
	CredentialID string `json:"credential_id,omitempty"`
	AdmissionID  string `json:"admission_id,omitempty"`
}

type Submission struct {
	ID           string `json:"submission_id"`
	Kind         string `json:"kind"`
	OriginalText string `json:"original_text"`
}

type callerContextKey struct{}
type ownerAnswerKey struct{}

// WithOwnerAnswer carries a card answer's provenance from the authenticated hub bus to Devices.
func WithOwnerAnswer(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownerAnswerKey{}, true)
}

func IsOwnerAnswer(ctx context.Context) bool {
	ok, _ := ctx.Value(ownerAnswerKey{}).(bool)
	return ok
}

func WithCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerContextKey{}, c)
}

func CallerOf(ctx context.Context) Caller { c, _ := ctx.Value(callerContextKey{}).(Caller); return c }

type modeActorKey struct{}

// WithModeActor carries display-only provenance from a trusted bus request.
func WithModeActor(ctx context.Context, a *Actor) context.Context {
	return context.WithValue(ctx, modeActorKey{}, a)
}

func ModeActorOf(ctx context.Context) *Actor {
	a, _ := ctx.Value(modeActorKey{}).(*Actor)
	return a
}

// AssistantModeActor identifies an internal assistant request in existing timeline clients.
func AssistantModeActor() *Actor { return &Actor{Kind: "assistant", DeviceName: "Persona"} }
