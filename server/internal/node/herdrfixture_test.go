package node

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

// The fixture must stop checks it owns before closing their socket and restoring
// package settings. Delivery tests still await firstWait explicitly before cleanup.
// Normal starts remain detached from the request that submitted them. A later
// receipt must still finish the check after that request has returned.
// Advancing a fake clock exposes an unnecessary wait without a flaky wall-time budget.
func TestFixtureShellIsAlreadySettled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, _ := testNode(t)
		began := time.Now()
		if err := n.settleShell(context.Background(), "unused"); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(began); elapsed != 0 {
			t.Fatalf("an already settled fixture shell waited %v", elapsed)
		}
	})
}
