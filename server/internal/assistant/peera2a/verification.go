package peera2a

import (
	"context"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"net/http"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/extwire"
)

// LeaseCredential describes a single grant admitted by its issuer. It contains no bearer material.
// The authenticated transport must supply the entire scope set, not a matching element of a broader grant.
type LeaseCredential assistantwire.ScopedIdentity

func (c LeaseCredential) validFor(id string) bool {
	return c.Issuer != "" && c.ManagerID != "" && c.ID != "" && c.Role == "scoped" && len(c.Scopes) == 1 && c.Scopes[0] == extwire.A2ALeasePrefix+id
}

func (c LeaseCredential) empty() bool {
	return c.Issuer == "" && c.ID == "" && c.ManagerID == "" && c.Role == "" && len(c.Scopes) == 0
}

type leaseCredentialKey struct{}

// WithLeaseCredential is for the authenticated manager transport. HTTP headers and request bodies
// cannot supply device identity. Without a proof only the legacy, unbound registrations can be used.
func WithLeaseCredential(ctx context.Context, c LeaseCredential) context.Context {
	c.Scopes = slices.Clone(c.Scopes)
	return context.WithValue(ctx, leaseCredentialKey{}, c)
}

func checkLeaseIdentity(ctx context.Context, tx *managerstore.PeerA2ATx, p managerstore.A2APeer) (bool, error) {
	a, err := tx.Identity(p.ID, p.IdentityGeneration)
	if err != nil {
		return false, err
	}
	if a.RevokedAt != nil {
		return false, errNotFound
	}
	if a.CredentialID == "" {
		return false, nil
	}
	c, _ := ctx.Value(leaseCredentialKey{}).(LeaseCredential)
	if !c.validFor(p.ID) || a.Issuer != c.Issuer || a.ManagerID != c.ManagerID || a.CredentialID != c.ID {
		return false, newError(http.StatusForbidden, CodeForbidden, "a matching device credential is required")
	}
	return a.VerifiedAt == nil, nil
}

func taskPeer(tx *managerstore.PeerA2ATx, r managerstore.PeerTask) (managerstore.A2APeer, error) {
	p, found, err := tx.Peer(r.PeerID)
	if err != nil {
		return p, err
	}
	if !found || p.IdentityGeneration != r.IdentityGeneration || bindingOf(p) != r.Binding {
		return p, errNotFound
	}
	return p, nil
}

// Check the same generation just before an outbound call. Revocation also closes the task in the writer,
// so a late network result cannot reopen it.
func activeConnection(ctx context.Context, st Store, expected managerstore.A2APeer) error {
	p, found, err := st.A2APeer(ctx, expected.ID)
	if err != nil {
		return err
	}
	if !found || !p.Enabled || p.IdentityGeneration != expected.IdentityGeneration || p.ConfigVersion != expected.ConfigVersion {
		return errStaleConnection
	}
	if standard(p.Binding) && p.ReviewState != ReviewApproved {
		return errCardReview
	}
	return nil
}
