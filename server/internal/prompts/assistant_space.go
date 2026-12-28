package prompts

// AssistantSpaceRules is the instructions of a track whose template is space (assistant/space_rules, #13472,
// docs/assistant/tracks.md "Tracks and kinds"): a short baseline, which the node follows with the track's SPACE.md.
type AssistantSpaceRules struct {
	Name     string // the assistant's own name; "" while it has none
	Owner    string // "" uses "the user"
	Title    string // the track's title, one line
	StateDir string // "" is ~/.persona
	DirName  string // the track's directory, relative to StateDir (tracks/<slug>)
	Notes    string // About me (persona_settings assistant.notes)
	Language string // the answer language's own name; "" is Chinese
}

func RenderAssistantSpaceRules(d AssistantSpaceRules) string {
	return render("assistant/space_rules", d)
}

// AssistantSpaceMD is a track's first SPACE.md (assistant/space_md). It provides a title,
// three empty sections for the owner and the state block that Persona keeps.
type AssistantSpaceMD struct {
	Title string
}

func RenderAssistantSpaceMD(d AssistantSpaceMD) string { return render("assistant/space_md", d) }
