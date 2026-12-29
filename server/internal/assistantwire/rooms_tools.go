package assistantwire

// The assistant's tools of the chats shared with a colleague (assistant/rooms/roomagent).
const (
	RoomReadTool = "room_read"
	RoomSendTool = "room_send"
	// RoomConfirmTool asks people in the room for a direct yes or no.
	RoomConfirmTool = "room_confirm"
)

// RoomTools are those tools, in the order the catalog lists them.
var RoomTools = []string{RoomReadTool, RoomSendTool, RoomConfirmTool}
