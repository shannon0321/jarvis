package extwire

import "time"

// WiringSourceKind identifies what contributes a tool or inbox item.
type WiringSourceKind string

const (
	WiringConnector WiringSourceKind = "connector"
	WiringComputer  WiringSourceKind = "computer" // computer use (Cua)
	WiringBrowser   WiringSourceKind = "browser"  // the browser (ego)
	WiringNativeMCP WiringSourceKind = "native"   // an extension's own MCP server, which the assistant's Claude runs itself
)

// WiringSource is one of them, as the manager already holds it: no computer, program or account is asked.
type WiringSource struct {
	ID, Name string
	Kind     WiringSourceKind
	// Extension contributes it ("" built in), and can switch it with the point's contribution.
	Extension, Point string
	State            string // a connector's state; "" when nothing says
	Enabled          bool
	Inbox            bool // a connector the inbox pulls from, with that switched on
	Pulls            bool // a connector the inbox can pull from
	LastSync         time.Time
	LastEvent        time.Time
	Tools            []string // every tool it offers, listed or not
	Confirm          []string // the tools that always ask first
	Machines         []string // the computers computer use or the browser is switched on for
}

// MachineControl is what the assistant can do on one Mac through the built-in plugins cua and ego, for its
// instructions and machines_list (assistant/machine_controls.go). The switches are the plugins' settings, which hold
// only Macs and stay put while a Mac is away; the rest is what the Mac's node said when last asked, empty until then.
type MachineControl struct {
	// ComputerUse is the driver cua is set to use (cua: Cua Driver, lcu, or auto: LCU where it is set up, else Cua
	// Driver); "" while computer use is off for the Mac.
	ComputerUse string
	// Driver is what a computer_* call drives there now (callBackend): auto until a status of the Mac says lcu.
	Driver string
	// Browser: ego is on for it (browser_look, browser_run).
	Browser bool
	// Reported: its node said what it has of the plugin's live screen since the manager started; ScreenSharing:
	// macOS's Screen Sharing answered then, so its live screen opens (web lib/computer.ts showsScreen).
	Reported, ScreenSharing bool
	// ScreenPermission is Persona Screen's Screen Recording (granted | missing | unknown), "" without the helper;
	// ScreenAsked: macOS was asked for this helper version (proto.ScreenVideo).
	ScreenPermission string
	ScreenAsked      bool
}
