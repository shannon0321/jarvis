package wsrelay

import "encoding/json"

// Command is the browser frame. Terminal control and mouse payloads use the
// caller's existing terminal types.
type Command[Control, Mouse any] struct {
	Type       string `json:"type"`
	MachineID  string `json:"machine_id"`
	SessionID  string `json:"session_id"`
	SinceSeq   int    `json:"since_seq"`
	ItemCursor string `json:"item_cursor"`
	LazyImages bool   `json:"lazy_images"`
	FoldWork   bool   `json:"fold_work"`
	DeviceName string `json:"device_name"`
	DeviceID   string `json:"device_id"` // register_desktop: the app's id for pushes
	Epoch      string `json:"epoch"`
	AfterSeq   int    `json:"after_seq"`
	// terminal_subscribe and terminal_input use the same terminal grid.
	Control  *Control `json:"control"`
	Takeover bool     `json:"takeover"`
	Text     string   `json:"text"`
	// The terminal_input wheel is in lines, positive toward history, at the given [column, row].
	Scroll int    `json:"scroll"`
	At     []int  `json:"at"`
	Click  []int  `json:"click"` // terminal_input tap at [column, row]
	Mouse  *Mouse `json:"mouse"`
	// fs_watch describes the open folders and whether cwd's Git status is visible.
	Cwd   string   `json:"cwd"`
	Paths []string `json:"paths"`
	Git   bool     `json:"git"`
	// The herdr commands share the view identity.
	ID    string `json:"id"`
	Data  string `json:"data"`
	B64   string `json:"b64"`
	Cols  int    `json:"cols"`
	Rows  int    `json:"rows"`
	Bytes int64  `json:"bytes"`
	Focus bool   `json:"focus"`
}

func DecodeCommand[Control, Mouse any](data []byte) (Command[Control, Mouse], error) {
	var cmd Command[Control, Mouse]
	err := json.Unmarshal(data, &cmd)
	return cmd, err
}
