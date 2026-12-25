package agentguard

import (
	"context"
	"strings"
)

type feedConvKey struct{}

// WithFeedConversation records the caller conversation that initiated a task message so
// routed feed entries stay on the caller's timeline instead of leaking into the to-do's origin.
func WithFeedConversation(ctx context.Context, conv string) context.Context {
	if conv = strings.TrimSpace(conv); conv == "" {
		return ctx
	}
	return context.WithValue(ctx, feedConvKey{}, conv)
}

// FeedConversationOf returns the caller conversation recorded by WithFeedConversation, or "".
func FeedConversationOf(ctx context.Context) string {
	v, _ := ctx.Value(feedConvKey{}).(string)
	return v
}

// RoutedFeedTarget chooses which conversation feed owns a routed message sent to a task's Agent.
// An independent leader/observer or non-origin supervisor keeps its routed echoes in its own feed
// (while todo timeline queries read across all conversations via FeedByRef), never polluting the
// main/origin conversation timeline.
func RoutedFeedTarget(origin, supervisor, explicit, observer string) string {
	if observer = strings.TrimSpace(observer); observer != "" {
		return observer
	}
	if explicit = strings.TrimSpace(explicit); explicit != "" && explicit != origin {
		return explicit
	}
	if supervisor = strings.TrimSpace(supervisor); supervisor != "" && supervisor != origin {
		return supervisor
	}
	return origin
}
