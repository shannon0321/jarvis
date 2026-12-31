package peera2a

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

const CodeConnectionChanged = "a2a_connection_changed"

var errAlreadyRegistered = newError(http.StatusConflict, CodePeerExists, "this peer is already registered")
var errStaleConnection = newError(http.StatusConflict, CodeConnectionChanged, "review the current connection before trying again")

func current(tx *managerstore.PeerA2ATx, expected managerstore.A2APeer) error {
	p, found, err := tx.Peer(expected.ID)
	if err != nil {
		return err
	}
	if !found || p.IdentityGeneration != expected.IdentityGeneration || p.ConfigVersion != expected.ConfigVersion {
		return errStaleConnection
	}
	return nil
}

// insertConnection is shared by owner HTTP registration and prepared operations.
// An address with a retired identity requires a new, independently authenticated grant.
func insertConnection(tx *managerstore.PeerA2ATx, p managerstore.A2APeer, identity managerstore.A2AIdentity) error {
	if _, found, err := tx.Peer(p.ID); err != nil {
		return err
	} else if found {
		return errAlreadyRegistered
	}
	next, err := tx.NextGeneration(p.ID)
	if err != nil {
		return err
	}
	if next != p.IdentityGeneration || next > 1 && identity.CredentialID == "" {
		return errStaleConnection
	}
	ok, err := tx.BindIdentity(p, identity)
	if err != nil {
		return err
	}
	if !ok {
		return errStaleConnection
	}
	return tx.InsertPeer(p)
}

// Configuration and scheme changes use the same optimistic boundary. All network work is done before entry.
func replaceConnection(ctx context.Context, st Store, p *managerstore.A2APeer, edit func(*managerstore.PeerA2ATx) error) error {
	err := st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		if leased(p.Binding) {
			if err := unmanaged(tx, *p); err != nil {
				return err
			}
		}
		ok, err := tx.ReplacePeer(*p)
		if err != nil {
			return err
		}
		if !ok {
			return errStaleConnection
		}
		if edit != nil {
			return edit(tx)
		}
		return nil
	})
	if err == nil {
		p.ConfigVersion++
	}
	return err
}

func unmanaged(tx *managerstore.PeerA2ATx, p managerstore.A2APeer) error {
	a, err := tx.Identity(p.ID, p.IdentityGeneration)
	if err != nil {
		return err
	}
	if a.CredentialID != "" || a.RevokedAt != nil {
		return errStaleConnection
	}
	return nil
}

// retireConnection is a local revocation barrier. Remote revocation is a separate issuer receipt.
func retireConnection(tx *managerstore.PeerA2ATx, p managerstore.A2APeer, now time.Time) error {
	removed, err := tx.DeletePeer(p)
	if err != nil {
		return err
	}
	if !removed {
		return errStaleConnection
	}
	if _, err = tx.DeleteA2ACredential(p.ID, ""); err != nil {
		return err
	}
	if err = tx.RetireIdentity(p, now); err != nil {
		return err
	}
	tasks, err := tx.OpenTasks(p)
	if err != nil {
		return err
	}
	for _, r := range tasks {
		if err := setState(&r, Report{State: StateCancelled, Error: "connection revoked"}, now); err != nil {
			return err
		}
		r.CancelRequested, r.LeaseID, r.LeaseExpiresAt = true, "", nil
		r.RoutedEpoch, r.A2AState = r.Epoch, string(a2awire.TaskStateCanceled)
		if err := tx.UpdateTask(r); err != nil {
			return err
		}
		if err := tx.AddEvent(managerstore.PeerTaskEvent{TaskID: r.ID, State: r.State, Source: "owner", Error: r.Error, At: now}); err != nil {
			return err
		}
	}
	return nil
}

// ConnectionChange is kept by the trusted approval coordinator, never decoded from a tool or an HTTP body.
// Approval binds the originating interaction and session. Grant contains issuer metadata only.
type ConnectionChange struct {
	Candidates                       []bus.CredentialMatch
	Signature                        string
	Watch                            managerstore.ConnectionWatch
	Binding, Endpoint, CardURL, Hash string
	Previous, PreviousTrust          string
	Source, Proof, Issuer, Manager   string
	Open                             int
	OperationID, Approval, PeerID    string
	Action                           string
	Generation, ConfigVersion        int64
	Name, TrustZone                  string
	Grant                            LeaseCredential
	ExpiresAt                        time.Time
}

func (c ConnectionChange) digest() string {
	sum := sha256.Sum256(mustJSON(c))
	return hex.EncodeToString(sum[:])
}

func (c ConnectionChange) validate() error {
	if c.OperationID == "" || len(c.OperationID) > 128 || hasControl(c.OperationID) || c.Approval == "" || len(c.Approval) > 256 || !ValidPeerID(c.PeerID) || c.Generation < 1 || c.ExpiresAt.IsZero() || c.ExpiresAt.Year() > 9999 || c.ExpiresAt.Year() < 1 {
		return badRequest("an operation requires an approval, peer, generation and deadline")
	}
	switch c.Action {
	case "register":
		if c.ConfigVersion != 0 || !c.Grant.validFor(c.PeerID) || !a2awire.TrustZone(c.TrustZone).Valid() {
			return badRequest("a new lease connection needs a single matching grant and a trust zone")
		}
	case "discover", "standard", "direct":
		if c.ConfigVersion != 0 || c.Source == "" || c.Manager == "" || c.Issuer == "" {
			return errControl
		}
	case "rotate":
		if c.ConfigVersion < 1 || !c.Grant.validFor(c.PeerID) || c.Source == "" || c.Open != 0 {
			return errControl
		}
	case "pause", "resume", "test", "trust":
		if c.ConfigVersion < 1 || c.Source == "" || !c.Grant.empty() {
			return errControl
		}
	case "revoke":
		if c.ConfigVersion < 1 || !c.Grant.empty() {
			return badRequest("revoke requires the existing connection version")
		}
	default:
		return badRequest("unknown connection change")
	}
	return nil
}

// ConnectionVersion pins a proposal to the current registration, or to the next generation if none exists.
// A missing registration has config version zero.
func (d *Domain) ConnectionVersion(ctx context.Context, id string) (generation, version int64, err error) {
	if !ValidPeerID(id) {
		return 0, 0, badRequest("invalid peer id")
	}
	st, err := d.store()
	if err != nil {
		return 0, 0, err
	}
	err = st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		p, exists, err := tx.Peer(id)
		if err != nil {
			return err
		}
		if exists {
			generation, version = p.IdentityGeneration, p.ConfigVersion
			return nil
		}
		generation, err = tx.NextGeneration(id)
		return err
	})
	return generation, version, err
}

// PrepareConnection records no executable parameters. The coordinator must retain the exact reviewed change.
func (d *Domain) PrepareConnection(ctx context.Context, c ConnectionChange) (managerstore.A2AOperation, error) {
	if err := c.validate(); err != nil {
		return managerstore.A2AOperation{}, err
	}
	st, err := d.store()
	if err != nil {
		return managerstore.A2AOperation{}, err
	}
	var receipt managerstore.A2AOperation
	err = st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		op, found, err := tx.Operation(c.OperationID)
		if err != nil {
			return err
		}
		if found {
			if op.Digest != c.digest() {
				return operationConflict()
			}
			receipt = op
			return expireOperation(tx, &receipt, d.now())
		}
		now := d.now()
		if !now.Before(c.ExpiresAt) {
			return errStaleConnection
		}
		receipt = managerstore.A2AOperation{ID: c.OperationID, Digest: c.digest(), PeerID: c.PeerID, State: "pending",
			Generation: c.Generation, ConfigVersion: c.ConfigVersion, ExpiresAt: c.ExpiresAt, UpdatedAt: now}
		return tx.PrepareOperation(receipt)
	})
	if err != nil {
		return managerstore.A2AOperation{}, err
	}
	return receipt, nil
}

func expireOperation(tx *managerstore.PeerA2ATx, op *managerstore.A2AOperation, now time.Time) error {
	if op.State == "pending" && !now.Before(op.ExpiresAt) {
		op.UpdatedAt, op.State = now, "expired"
		return tx.ResolveOperation(*op)
	}
	return nil
}

// ConnectionOperation reconciles a lost result without replaying the operation.
func (d *Domain) ConnectionOperation(ctx context.Context, id string) (managerstore.A2AOperation, error) {
	st, err := d.store()
	if err != nil {
		return managerstore.A2AOperation{}, err
	}
	var receipt managerstore.A2AOperation
	err = st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		op, found, err := tx.Operation(id)
		if err != nil {
			return err
		}
		if !found {
			return errNotFound
		}
		receipt = op
		return expireOperation(tx, &receipt, d.now())
	})
	if err != nil {
		return managerstore.A2AOperation{}, err
	}
	return receipt, nil
}

func operationConflict() error {
	return newError(http.StatusConflict, CodeIdempotencyConflict, "the operation id belongs to a different connection change")
}

// ResolveConnection is an internal continuation for the approval coordinator only. No HTTP or MCP method
// may pass an allow flag here. The receipt and effect share the same immediate transaction.
func (d *Domain) ResolveConnection(ctx context.Context, c ConnectionChange, allowed bool) (managerstore.A2AOperation, error) {
	st, err := d.store()
	if err != nil {
		return managerstore.A2AOperation{}, err
	}
	var receipt managerstore.A2AOperation
	var prepared managerstore.A2APeer
	if err := c.validate(); err != nil {
		return receipt, err
	}
	if allowed && (c.Action == "register" || c.Action == "rotate" || c.Action == "direct" || c.Action == "standard") {
		req := PeerRequest{ID: c.PeerID, Name: &c.Name, TrustZone: &c.TrustZone, Binding: cmpOr(c.Binding, string(a2awire.BindingReversePullLease))}
		if c.Action == "direct" {
			req.EndpointURL = &c.Endpoint
		}
		if c.Action == "standard" {
			req.CardURL = &c.CardURL
			req.ApprovedSHA256 = c.Hash
		}
		prepared, err = d.prepareRegistration(ctx, req)
		if err == nil {
			if !leased(prepared.Binding) && prepared.EndpointURL != c.Endpoint {
				return receipt, errStaleConnection
			}
			v := decodeV1(prepared)
			v.Managed = true
			prepared.V1 = mustJSON(v)
		}
		if strings.HasPrefix(c.Grant.ID, "pending:") {
			prepared.Enabled = false
		}

		if err != nil {
			return managerstore.A2AOperation{}, err
		}
	}
	err = st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		op, found, err := tx.Operation(c.OperationID)
		if err != nil {
			return err
		}
		if !found || op.Digest != c.digest() {
			return operationConflict()
		}
		receipt = op
		now := d.now()
		if err := expireOperation(tx, &receipt, now); err != nil || receipt.State != "pending" {
			return err
		}
		receipt.UpdatedAt = now
		if !allowed {
			receipt.State = "declined"
		} else {
			if len(c.Candidates) > 0 {
				selected, _ := ctx.Value(grantSelection{}).(string)
				if selected == "" {
					return errControl
				}
				c.Grant.ID = selected
			}
			result, err := applyReviewed(tx, c, prepared, now)
			if (err == errStaleConnection || err == errAlreadyRegistered) && c.Action != "rotate" {
				receipt.State = "stale"
			} else if err != nil {
				return err
			} else {
				receipt.State = "registered"
				if c.Action == "revoke" {
					receipt.State = "revoked"
				}
				if w := c.Watch; w.Operation != "" && c.Action != "discover" {
					w.Deadline = now.Add(2 * time.Minute)
					w.Result = result
					w.Device = assistantwire.DecisionOf(ctx).DeviceID
					// A direct change has no approving device and cannot attach a credential.
					if w.Device == "" && approval.Settings(ctx) != approval.Direct {
						return errControl
					}
					if err := tx.WatchConnection(w); err != nil {
						return err
					}
				}
			}
		}
		if c.Action == "rotate" && receipt.State == "registered" {
			receipt.Generation++
		}
		return tx.ResolveOperation(receipt)
	})
	if err != nil {
		return managerstore.A2AOperation{}, err
	}
	return receipt, nil
}

func applyReviewed(tx *managerstore.PeerA2ATx, c ConnectionChange, p managerstore.A2APeer, now time.Time) (string, error) {
	if c.Action == "discover" {
		return "", nil
	}
	if c.ConfigVersion != 0 {
		old, found, err := tx.Peer(c.PeerID)
		if err != nil {
			return "", err
		}
		if !found || old.ConfigVersion != c.ConfigVersion || old.IdentityGeneration != c.Generation {
			return "", errStaleConnection
		}
		if c.Source != "" {
			tasks, err := tx.OpenTasks(old)
			if err != nil {
				return "", err
			}
			if len(tasks) != c.Open {
				return "", errStaleConnection
			}
		}
		switch c.Action {
		case "revoke":
			return "revoked", retireConnection(tx, old, now)
		case "rotate":
			if c.Open != 0 {
				return "", errStaleConnection
			}
			if err := retireConnection(tx, old, now); err != nil {
				return "", err
			}
			p.ConfigVersion = old.ConfigVersion + 1
		case "test":
			if standard(old.Binding) {
				return "card_verified", nil
			}
			if !leased(old.Binding) {
				return "interface_unverified", nil
			}
			return "", nil
		default:
			switch c.Action {
			case "pause":
				old.Enabled = false
			case "resume":
				old.Enabled = true
			case "trust":
				old.TrustZone = c.TrustZone
			default:
				return "", errControl
			}
			old.UpdatedAt = now
			ok, err := tx.ReplacePeer(old)
			if err != nil {
				return "", err
			}
			if !ok {
				return "", errStaleConnection
			}
			return c.Action, nil
		}
	}
	p.IdentityGeneration = c.Generation
	if c.Action == "rotate" {
		p.IdentityGeneration++
	}
	a := managerstore.A2AIdentity{Issuer: c.Grant.Issuer, ManagerID: c.Grant.ManagerID, CredentialID: c.Grant.ID}
	result := ""
	if !leased(p.Binding) {
		a = managerstore.A2AIdentity{Issuer: c.Issuer, ManagerID: c.Manager, CredentialID: "direct:" + c.OperationID}
		result = "interface_unverified"
		if standard(p.Binding) {
			result = "card_verified"
		}
	}
	return result, insertConnection(tx, p, a)
}
