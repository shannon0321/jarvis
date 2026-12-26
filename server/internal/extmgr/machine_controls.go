package extmgr

import (
	"slices"

	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type MachineControl = extwire.MachineControl

// MachineControls are the Macs cua or ego is on for, by machine id; nil while neither is on for any.
func (h *Manager) MachineControls() map[string]MachineControl {
	cua, ego := h.cua(), h.machineExtension(egoExtensionID)
	if len(cua.Machines) == 0 && len(ego.Machines) == 0 {
		return nil
	}
	out := map[string]MachineControl{}
	for _, m := range h.machinesNow() {
		id := m.cfg.ID
		var mc MachineControl
		if slices.Contains(cua.Machines, id) {
			mc.ComputerUse, mc.Driver = cua.backend(), h.callBackend(m)
		}
		mc.Browser = slices.Contains(ego.Machines, id)
		if mc.ComputerUse == "" && !mc.Browser {
			continue
		}
		m.mu.Lock()
		computer, browser := m.computer, m.browser
		m.mu.Unlock()
		// The live screen is the one of the plugin that is on for the Mac, cua's first (showsScreen): both read the
		// same Screen Sharing and the same helper.
		var video *proto.ScreenVideo
		switch {
		case mc.ComputerUse != "" && computer != nil:
			mc.Reported, mc.ScreenSharing, video = true, computer.ScreenSharing, computer.ScreenVideo
		case mc.ComputerUse == "" && browser != nil:
			mc.Reported, mc.ScreenSharing, video = true, browser.ScreenSharing, browser.ScreenVideo
		}
		if video != nil {
			mc.ScreenPermission, mc.ScreenAsked = video.Permission, video.Asked
		}
		out[id] = mc
	}
	return out
}
