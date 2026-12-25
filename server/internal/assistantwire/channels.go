package assistantwire

import (
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ---- the channels: chat app extensions ----

// Which conversation a channel talks to, following the turn and sending its answer back, what is asked there and its
// answer, the commands, the pushes and the sync mirror are the assistant's; the manager keeps the transport — the
// plugins' channel programs — and hands the assistant what comes in. The channels' routes are the assistant's (Routes)
// except binding (POST …/bind: credentials, sign-in fields): no secret of a channel passes through the assistant.
// What answers a card in a channel carries the owner's action (InteractionsOwnerAction): the manager issued it when it
// handed the owner's press or message over, and takes it once — the assistant can't approve anything on its own.
const (
	// MethodChannelReceive: ChannelReceive → {}: the owner's message from a plugin's channel, taken (not its turn).
	MethodChannelReceive = "channels.receive"
	// MethodChannelUnbound: ChannelUnbound → {}: clear the channel's pending turns and text questions before
	// signing out finishes, including a connector that revoked its own authorization.
	MethodChannelUnbound = "channels.unbound"

	// EventInteractionAnnounced: InteractionAnnounced, one way: a new card (not a quiet task's).
	EventInteractionAnnounced = "interaction.announced"
	// EventInteractionEnded: InteractionEnded, one way: a card is over — answered (with the resolution), withdrawn,
	// expired.
	EventInteractionEnded = "interaction.ended"
	// EventSessionItems and EventSessionDelta: SessionItems / SessionDelta, one way: a conversation the assistant
	// follows (DeviceSessionFollow) has new items, or is writing text.
	EventSessionItems = "session.items"
	EventSessionDelta = "session.delta"
	// EventChannelNoted: ChannelNoted, one way: a channel's message went into a conversation through the apps' routes
	// (a voice conversation's errand: client_msg_id voice-…).
	EventChannelNoted = "channels.noted"

	// The hub's device methods for the channels' turns.
	// DeviceSessionFollow: {session_id} → {}: the conversation's new items and the text it writes come as
	// EventSessionItems / EventSessionDelta until DeviceSessionUnfollow, or until the assistant disconnects.
	DeviceSessionFollow   = "session.follow"
	DeviceSessionUnfollow = "session.unfollow"
	// DeviceSessionSendOnce: the node's session.send params (with client_msg_id) → {}: sent under the apps' once-only
	// guard — a message id already delivered is not sent again, one whose send was cut off is refused.
	DeviceSessionSendOnce = "session.send_once"

	// DeviceAssistantAnswerAgain is a node send that must match the completed transcript tail.
	// The manager and node both use this distinct method, so an older peer cannot
	// silently ignore the guard. The hub claims the client_msg_id before forwarding.
	DeviceAssistantAnswerAgain = "assistant.answer_again"
	CodeAnswerAgainChanged     = "assistant_answer_again_changed"

	// AppChannels is the plugins' channel programs, and the list of every channel as the transport has it.
	AppChannels = "channels"
	// ChannelsList: {} → {channels: [channel.View]}: every channel without what is the assistant's (targets, the
	// plugin channels' features).
	ChannelsList = "channels.list"
	// ChannelsSend: {channel, ref, text, kind, reply_to?} → {message_id?}: one piece to the owner (retried with the same
	// ref); CodeCannotSend when there is nowhere to send to yet.
	ChannelsSend = "channels.send"
	// ChannelsTyping: {channel, on} → {}.
	ChannelsTyping = "channels.typing"
	// ChannelsEnable: {channel, on} → {}: the plugin (and its connector) switched.
	ChannelsEnable = "channels.enable"
	// ChannelsUnbind: {channel} → {}: signed out, unpaired.
	ChannelsUnbind = "channels.unbind"

	// InteractionsResolve: {interaction_id, resolution, action, channel} → {ok, status}: the card answered as the user
	// answered it in channel. action is the owner's action the hub handed over with that press or message there
	// (single use; a card's is for that card only, a message's for a kind of card the channel takes a typed answer
	// for); without one, or with another channel's, the hub refuses. ok false (status as InteractionsGet's) when it is no
	// longer pending, an error when the answer does not fit it.
	InteractionsResolve = "interactions.resolve"

	// CodeCannotSend: a channel has nowhere to send to yet (channel.CodeCannotSend).
	CodeCannotSend = "cannot_send"
	// CodeTryAgain: the assistant could not take an owner's message now (what it needs of the hub did not answer):
	// the hub hands it over again, as after a cut-off call.
	CodeTryAgain = "try_again"
)

// ChannelReceive is channels.receive's params.
type ChannelReceive struct {
	Channel string          `json:"channel"`
	Message json.RawMessage `json:"message"` // channel.Message
	// Action is the owner's action: what answers a card with this message passes it (InteractionsResolve).
	Action string `json:"action,omitempty"`
}

// ChannelUnbound is channels.unbound's params.
type ChannelUnbound struct {
	Channel string `json:"channel"`
}

// ChannelNoted is channels.noted's params.
type ChannelNoted struct {
	Channel   string `json:"channel"`
	MachineID string `json:"machine_id"`
	SessionID string `json:"session_id"`
}

// InteractionAnnounced is interaction.announced's params.
type InteractionAnnounced struct {
	Interaction proto.Interaction `json:"interaction"`
}

// InteractionEnded is interaction.ended's params: Resolution when it was answered (how, for its cards), nil when it
// ended otherwise (withdrawn, expired, answered and gone).
type InteractionEnded struct {
	Interaction proto.Interaction `json:"interaction"`
	Resolution  *proto.Resolution `json:"resolution,omitempty"`
}

// SessionItems is session.items's params.
type SessionItems struct {
	MachineID string       `json:"machine_id"`
	SessionID string       `json:"session_id"`
	Items     []proto.Item `json:"items"`
}

// SessionDelta is session.delta's params: the text the conversation is writing now.
type SessionDelta struct {
	MachineID string `json:"machine_id"`
	SessionID string `json:"session_id"`
	Text      string `json:"text"`
}

// ChannelsReport is what the hub shows of the channels, in the snapshot (Snapshot.Channels): which channels each
// conversation's messages came from (the session lists' channels), and the conversations whose turn a channel follows
// now or answered lately (the hub's finished push leaves those out: the answer is in the channel). Small, whole every
// time; null while the channels' state could not be read (the hub keeps the last).
type ChannelsReport struct {
	Marks []ChannelMark `json:"marks"`
	Turns []ChannelTurn `json:"turns"`
}

// ChannelMark is one conversation's channels, newest first.
type ChannelMark struct {
	MachineID string   `json:"machine_id"`
	SessionID string   `json:"session_id"`
	Channels  []string `json:"channels"`
}

// ChannelTurn is a conversation a channel's turn is followed in (Answered zero) or was answered in at Answered.
type ChannelTurn struct {
	MachineID string    `json:"machine_id"`
	SessionID string    `json:"session_id"`
	Answered  time.Time `json:"answered,omitzero"`
}
