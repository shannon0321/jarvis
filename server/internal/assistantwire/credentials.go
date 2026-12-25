package assistantwire

import "context"

// ScopedIdentity is the entire grant authenticated by the Hub, separate from human submissions.
type ScopedIdentity struct {
	Issuer    string   `json:"issuer"`
	ManagerID string   `json:"manager_id"`
	ID        string   `json:"id"`
	Role      string   `json:"role"`
	Scopes    []string `json:"scopes"`
}

// DeviceDecision exists only on a freshly authenticated native resolve.
type DeviceDecision struct {
	Issuer        string `json:"issuer"`
	ManagerID     string `json:"manager_id"`
	DeviceID      string `json:"device_id"`
	InteractionID string `json:"interaction_id"`
}
type decisionKey struct{}

func WithDeviceDecision(ctx context.Context, d DeviceDecision) context.Context {
	return context.WithValue(ctx, decisionKey{}, d)
}
func DecisionOf(ctx context.Context) DeviceDecision {
	d, _ := ctx.Value(decisionKey{}).(DeviceDecision)
	return d
}
