package assistantrt

import "github.com/shannon0321/jarvis/server/internal/proto"

// ---- a fallback that can hold the conversation (#10277) ----
//
// The bounded recovery (#3204) once moved a Codex conversation from a 1M-context model to the next entry of the
// launcher's list, a 131k one, while the conversation's fixed part (instructions, tool declarations, the message) was
// 166–194k tokens: Codex compacted before every step and the turn never ended. The list Codex's model/list gives
// carries no window. The native cache can supply model windows, and managed provider configurations can declare limits.

// ModelFit is what a fallback must fit: need, the conversation's last request with room to answer (0 when the
// transcript has not said); prefer, the window of the model the conversation was asked to run (0 when not known); and
// windows, the windows the launcher's catalog declares by model id (none: nothing is skipped or put first).
type ModelFit struct {
	need, prefer int
	windows      map[string]int
}

// Requirement returns the needed context and whether any catalog windows are available.
func (f ModelFit) Requirement() (tokens int, knownWindows bool) { return f.need, len(f.windows) > 0 }

// CatalogWindow returns the declared window for an exact catalog ID.
func (f ModelFit) CatalogWindow(id string) int { return f.windows[id] }

// window is m's declared window, 0 when the catalog declares none for it.
func (f ModelFit) window(m proto.AgentModel) int {
	if w := f.windows[m.ID]; w > 0 {
		return w
	}
	if m.Resolved != "" {
		return f.windows[m.Resolved]
	}
	return 0
}

// holds: m's window, when known, takes the conversation.
func (f ModelFit) holds(m proto.AgentModel) bool {
	w := f.window(m)
	return w == 0 || f.need == 0 || w >= f.need
}

// preferred: m's window, when known, is at least the asked-for model's.
func (f ModelFit) preferred(m proto.AgentModel) bool {
	return f.prefer > 0 && f.window(m) >= f.prefer
}

// windowNeed is the window a fallback needs for a conversation whose last request took tokens: that request
// and a quarter more for the reply and the next one. A model with less compacts at once, and when what survives a
// compaction is already above its limit, before every step after that (#10278).
func windowNeed(tokens int) int {
	if tokens <= 0 {
		return 0
	}
	return tokens + tokens/4
}

// FitModel measures the conversation and looks up its requested or last model's window.
func FitModel(list proto.LauncherModels, configured, current string, tokens, recorded int, windows map[string]int) ModelFit {
	fit := ModelFit{need: windowNeed(tokens), prefer: recorded, windows: windows}
	for _, model := range []string{configured, ResolvedDefault(list, configured), current} {
		if w := windows[model]; model != "" && w > 0 {
			fit.prefer = w
			break
		}
	}
	return fit
}

// NextModel is the next concrete entry in the launcher's own ordered list: the entries after current, then
// those before it (#10277). "default" is a placeholder, not a fallback. A configured model ID can match an alias's
// resolved model; custom entries absent from the list start at its first concrete entry. Where fit knows the windows
// (a Codex launcher's catalog), an entry whose window cannot hold the conversation is skipped, and those whose window is
// at least the asked-for model's come first; with none known the order is the list's. Nothing here invents an order
// for the named Agent presets in ModelProfile.Tiers.
func NextModel(list proto.LauncherModels, current string, used map[string]bool, fit ModelFit) (string, bool) {
	if list.Locked != "" {
		return "", false
	}
	at := -1
	if current == "" || current == "default" {
		for _, m := range list.Models {
			if m.Default || m.ID == "default" {
				// A failed request may never emit message_start. Resolve the default to avoid selecting its own alias again.
				current = m.Resolved
				if current == "" && m.ID != "default" {
					current = m.ID
				}
				break
			}
		}
	}
	for i, m := range list.Models {
		if current != "" && (m.ID == current || m.Resolved == current) {
			at = i
			break
		}
	}
	order := make([]int, 0, len(list.Models))
	for i := at + 1; i < len(list.Models); i++ {
		order = append(order, i)
	}
	for i := 0; i < at; i++ {
		order = append(order, i)
	}
	next := ""
	for _, i := range order {
		m := list.Models[i]
		if m.Default || m.ID == "" || m.ID == "default" || !proto.ValidModelID(m.ID) || m.ID == current ||
			(m.Resolved != "" && (m.Resolved == current || used[m.Resolved])) || used[m.ID] || !fit.holds(m) {
			continue
		}
		if fit.preferred(m) {
			return m.ID, true
		}
		if next == "" {
			next = m.ID
		}
	}
	return next, next != ""
}

// ResolvedDefault is the model the launcher's default stands for, when current is that default (unnamed or
// "default"); "" otherwise.
func ResolvedDefault(list proto.LauncherModels, current string) string {
	if current != "" && current != "default" {
		return ""
	}
	for _, m := range list.Models {
		if m.Default || m.ID == "default" {
			if m.Resolved != "" {
				return m.Resolved
			}
			if m.ID != "default" {
				return m.ID
			}
			return ""
		}
	}
	return ""
}
