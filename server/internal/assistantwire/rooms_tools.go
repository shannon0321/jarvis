package assistantwire

// The assistant's tools of the chats shared with a colleague (assistant/rooms/roomagent).
const (
	RoomReadTool = "room_read"
	RoomSendTool = "room_send"
)

// RoomTools are those tools, in the order the catalog lists them.
var RoomTools = []string{RoomReadTool, RoomSendTool}
