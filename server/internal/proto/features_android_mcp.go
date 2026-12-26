package proto

type AndroidStatusRequest struct {
	Enabled  bool   `json:"enabled,omitempty"`
	Language string `json:"language,omitempty"`
}

type AndroidState string

const (
	AndroidReady          AndroidState = "ready"
	AndroidLocked         AndroidState = "locked"
	AndroidUnauthorized   AndroidState = "unauthorized"
	AndroidUnplugged      AndroidState = "unplugged"
	AndroidMissingADB     AndroidState = "missing_adb"
	AndroidMissingRuntime AndroidState = "missing_runtime"
)

// AndroidStatus reports a point-in-time observation of the preferred connected phone.
type AndroidStatus struct {
	Enabled    bool         `json:"enabled"`
	Ready      bool         `json:"ready"`
	State      AndroidState `json:"state,omitempty"`
	Model      string       `json:"model,omitempty"`
	Connection string       `json:"connection,omitempty"`
	Locked     *bool        `json:"locked,omitempty"`
	Authorized *bool        `json:"authorized,omitempty"`
	Note       string       `json:"note,omitempty"`
}
