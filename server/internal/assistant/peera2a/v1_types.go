package peera2a

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
)

// A2A v1.0: besides its original push (persona-push-v1, unchanged), a peer may be a standard A2A v1.0 agent
// (standard-a2a-v1: its card read with no credential, signed or not, approved by the owner, its credentials sealed and
// sent only to its interface's origin) or a private agent that pulls its tasks under a lease (reverse-pull-lease).
// Every task to any of them is one envelope of the engine (internal/a2aengine): the outbound red line, the binding,
// the audit.

// peerV1 is the part of a peer's A2A v1.0 entry kept as JSON (v1_json).
type peerV1 struct {
	Managed                bool       `json:"managed,omitempty"`
	ProtocolBinding        string     `json:"protocol_binding,omitempty"`
	ProtocolVersion        string     `json:"protocol_version,omitempty"`
	Tenant                 string     `json:"tenant,omitempty"`
	SecuritySHA256         string     `json:"security_sha256,omitempty"`
	ApprovedSecuritySHA256 string     `json:"approved_security_sha256,omitempty"`
	ReviewChanged          []string   `json:"review_changed,omitempty"`
	ReviewDetectedAt       *time.Time `json:"review_detected_at,omitempty"`
	JWSStatus              string     `json:"jws_status,omitempty"`
	JWSKID                 string     `json:"jws_kid,omitempty"`
	JWSThumbprint          string     `json:"jws_thumbprint,omitempty"`
	JWSError               string     `json:"jws_error,omitempty"`
	Streaming              bool       `json:"streaming,omitempty"`
	ExtendedCard           bool       `json:"extended_card,omitempty"`
	Warnings               []string   `json:"warnings,omitempty"`
	LastPullAt             *time.Time `json:"last_pull_at,omitempty"`
}

// The review states of a standard peer's card.
const (
	ReviewApproved = "approved"
	ReviewPending  = "pending_review"
)

// SkillSummary is a skill as the API lists it.
type SkillSummary struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

// SchemeSummary is a security scheme of a card: its kind, a short readable detail, whether Persona can satisfy it,
// and a warning code when it is weak (an API key in the query).
type SchemeSummary struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Detail    string `json:"detail"`
	Supported bool   `json:"supported"`
	Warning   string `json:"warning,omitempty"`
}

// CredentialSummary is a stored credential as the API shows it: never the secret, only that there is one, its
// scheme, the origin it is sent to, the first 8 hex digits of its SHA-256 and when its token expires.
type CredentialSummary struct {
	SchemeID          string     `json:"scheme_id"`
	Kind              string     `json:"kind"`
	HasCredential     bool       `json:"has_credential"`
	InterfaceOrigin   string     `json:"interface_origin"`
	Fingerprint       string     `json:"fingerprint,omitempty"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`
	TokenURLConfirmed bool       `json:"token_url_confirmed,omitempty"`
	OriginMismatch    bool       `json:"origin_mismatch,omitempty"`
}

// JWSSummary is a card's signature check.
type JWSSummary struct {
	Mode             string `json:"mode"`
	Status           string `json:"status"`
	KID              string `json:"kid,omitempty"`
	Thumbprint       string `json:"thumbprint,omitempty"`
	PinnedThumbprint string `json:"pinned_thumbprint,omitempty"`
	Error            string `json:"error,omitempty"`
}

// ReviewSummary says whether a card change waits for the owner.
type ReviewSummary struct {
	State      string     `json:"state"`
	Changed    []string   `json:"changed,omitempty"`
	DetectedAt *time.Time `json:"detected_at,omitempty"`
}

// LeaseSummary is a reverse pull-lease peer's queue.
type LeaseSummary struct {
	Scope        string     `json:"scope"`
	ActiveLeases int        `json:"active_leases"`
	Waiting      int        `json:"waiting"`
	LastPullAt   *time.Time `json:"last_pull_at,omitempty"`
}

// InterfaceSummary is an interface of a discovered card and whether Persona can speak it.
type InterfaceSummary struct {
	URL             string `json:"url"`
	ProtocolBinding string `json:"protocol_binding"`
	ProtocolVersion string `json:"protocol_version"`
	Supported       bool   `json:"supported"`
}

// DiscoverRequest reads a standard agent's card before it is registered.
type DiscoverRequest struct {
	URL              string `json:"url"`
	EgressPolicy     string `json:"egress_policy,omitempty"`
	JWSMode          string `json:"jws_mode,omitempty"`
	PinnedThumbprint string `json:"pinned_thumbprint,omitempty"`
}

// Discovery is what a card says, checked: what the owner approves when registering the agent.
type Discovery struct {
	CardURL         string             `json:"card_url"`
	CardSHA256      string             `json:"card_sha256"`
	SecuritySHA256  string             `json:"security_sha256"`
	SuggestedID     string             `json:"suggested_id"`
	Name            string             `json:"name"`
	Description     string             `json:"description"`
	Version         string             `json:"version"`
	Provider        string             `json:"provider,omitempty"`
	Interfaces      []InterfaceSummary `json:"interfaces"`
	Skills          []SkillSummary     `json:"skills"`
	SecuritySchemes []SchemeSummary    `json:"security_schemes"`
	JWS             JWSSummary         `json:"jws"`
	Streaming       bool               `json:"streaming"`
	Warnings        []string           `json:"warnings"`
}

// CredentialRequest writes one credential (write-only: nothing of it is ever read back).
type CredentialRequest struct {
	Kind            string   `json:"kind"`
	Token           string   `json:"token,omitempty"`
	Username        string   `json:"username,omitempty"`
	Password        string   `json:"password,omitempty"`
	Key             string   `json:"key,omitempty"`
	ClientID        string   `json:"client_id,omitempty"`
	ClientSecret    string   `json:"client_secret,omitempty"`
	Scopes          []string `json:"scopes,omitempty"`
	ConfirmTokenURL bool     `json:"confirm_token_url,omitempty"`
}

// The credential kinds.
const (
	CredBearer            = "bearer"
	CredBasic             = "basic"
	CredAPIKey            = "api_key"
	CredClientCredentials = "oauth2_client_credentials"
)

// credentialConfig is what of a credential is not secret (config_json).
type credentialConfig struct {
	Username          string   `json:"username,omitempty"`
	APIKeyIn          string   `json:"api_key_in,omitempty"`
	APIKeyName        string   `json:"api_key_name,omitempty"`
	TokenURL          string   `json:"token_url,omitempty"`
	ClientID          string   `json:"client_id,omitempty"`
	Scopes            []string `json:"scopes,omitempty"`
	TokenURLConfirmed bool     `json:"token_url_confirmed,omitempty"`
}

// ApproveRequest approves the card a peer now shows.
type ApproveRequest struct {
	CardSHA256 string `json:"card_sha256"`
}

// TestResult is a connection test: the card read again with no credential, and the credentials tried.
type TestResult struct {
	OK     bool   `json:"ok"`
	Card   string `json:"card"` // ok | changed | error
	Auth   string `json:"auth"` // ok | missing | error | none
	Detail string `json:"detail,omitempty"`
}

// ArtifactView is an artifact of a task as the API shows it, its parts clipped.
type ArtifactView struct {
	ArtifactID  string     `json:"artifact_id"`
	Name        string     `json:"name,omitempty"`
	Description string     `json:"description,omitempty"`
	Parts       []PartView `json:"parts"`
	Bytes       int        `json:"bytes"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// PartView is one part, readable.
type PartView struct {
	Kind      string          `json:"kind"`
	Text      string          `json:"text,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	URL       string          `json:"url,omitempty"`
	MediaType string          `json:"media_type,omitempty"`
	Filename  string          `json:"filename,omitempty"`
	Bytes     int             `json:"bytes,omitempty"`
}

// More stable error codes.
const (
	CodeCardChanged       = "a2a_card_changed"
	CodeCardReview        = "a2a_card_review"
	CodeJWSFailed         = "a2a_jws_failed"
	CodeEgressRefused     = "a2a_egress_refused"
	CodeTokenURLUnconfirm = "a2a_token_url_unconfirmed"
	CodeSchemeUnsupported = "a2a_scheme_unsupported"
	CodeLeaseMismatch     = "a2a_lease_mismatch"
)

var errCardReview = newError(http.StatusConflict, CodeCardReview,
	"the peer's card changed in a security-critical way; the owner must review and approve it first")

// standard reports whether the peer is a standard A2A v1.0 agent.
func standard(binding string) bool { return binding == string(a2awire.BindingStandardA2A) }

// leased reports whether the peer pulls its tasks.
func leased(binding string) bool { return binding == string(a2awire.BindingReversePullLease) }
