package bus

import (
	"context"
	"time"
)

const (
	// EventCredentialRevoked tells managers which device credential was signed out.
	EventCredentialRevoked = "credential.revoked"
	// MethodCredentialRevoked checks a queued message's sender even if its manager missed the event.
	MethodCredentialRevoked = "credential.is_revoked"
)

// DeviceCredential identifies a device credential by its hub-issued ID.
type DeviceCredential struct {
	ID string `json:"credential_id"`
}

// CredentialStatus is the hub's answer about a device credential.
type CredentialStatus struct {
	Revoked bool `json:"revoked"`
}

// CredentialRevoked checks the hub before a manager sends a queued message with device provenance.
func CredentialRevoked(ctx context.Context, call func(context.Context, string, any, any) error, id string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var status CredentialStatus
	err := call(ctx, MethodCredentialRevoked, DeviceCredential{ID: id}, &status)
	return status.Revoked, err
}

const MethodScopedCredentials = "credential.scoped_v1"

// MethodEndScopedCredential ends the device credentials whose only scope is the query's: a manager asks for it when
// what they opened is over. The hub allows it for the credential of a shared chat's link (a2a.room:<id>) only.
const MethodEndScopedCredential = "credential.end_scoped_v1"

type CredentialQuery struct {
	Scope string `json:"scope"`
}
type CredentialMatches struct {
	Issuer    string            `json:"issuer"`
	ManagerID string            `json:"manager_id"`
	Matches   []CredentialMatch `json:"matches"`
}
type CredentialMatch struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
}
