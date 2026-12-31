package devicewire

import "context"

type logicalInputKey struct{}

// WithLogicalInput identifies a Manager dispatch whose durable record owns
// retry. The interaction gate must still enforce admission.
func WithLogicalInput(ctx context.Context) context.Context {
	return context.WithValue(ctx, logicalInputKey{}, true)
}

func LogicalInput(ctx context.Context) bool {
	return ctx.Value(logicalInputKey{}) != nil
}
