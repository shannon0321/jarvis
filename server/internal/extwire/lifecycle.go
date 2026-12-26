package extwire

import "github.com/shannon0321/jarvis/sdk/go/wire"

func LifecycleHookPlane(event string) string {
	switch event {
	case wire.LifecycleHookEventPreCompact:
		return wire.LifecycleHookPlaneNode
	case wire.LifecycleHookEventNodeUpgrade:
		return wire.LifecycleHookPlaneManager
	case wire.LifecycleHookEventSessionStart, wire.LifecycleHookEventUserInputSubmit, wire.LifecycleHookEventTurnStart,
		wire.LifecycleHookEventPreToolCall, wire.LifecycleHookEventPostToolCall, wire.LifecycleHookEventInteractionRequested,
		wire.LifecycleHookEventTurnEnd, wire.LifecycleHookEventSessionIdle:
		return wire.LifecycleHookPlaneNode
	case wire.LifecycleHookEventTaskPlanned, wire.LifecycleHookEventTaskSignalRaised, wire.LifecycleHookEventTaskReviewed,
		wire.LifecycleHookEventOwnerEscalated, wire.LifecycleHookEventInboxReceived,
		wire.LifecycleHookEventChannelReceived, wire.LifecycleHookEventChannelSend,
		wire.LifecycleHookEventA2ASend, wire.LifecycleHookEventA2AReceived:
		return wire.LifecycleHookPlaneManager
	}
	return ""
}
