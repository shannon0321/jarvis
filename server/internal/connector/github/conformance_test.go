package github

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/connector/conformance"
)

// GitHub is one implementation of the connector protocol: what it gives directly, it gives through the wire.
func TestConformance(t *testing.T) {
	m := &machine{tokens: []string{oldToken}}
	c := New(Config{Auth: AuthConfig{FromMachine: "mac"}}, "Mac", m.fetch)
	conformance.Check(t, c)
}
