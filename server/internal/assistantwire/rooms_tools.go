package assistantwire

// The assistant's tools of the chats shared with a colleague (assistant/rooms/roomagent).
const (
	RoomReadTool = "room_read"
	RoomSendTool = "room_send"
	// RoomConfirmTool asks a chat's people for a yes or a no, or answers such a question.
	RoomConfirmTool = "room_confirm"
)

// RoomTools are those tools, in the order the catalog lists them.
var RoomTools = []string{RoomReadTool, RoomSendTool, RoomConfirmTool}
