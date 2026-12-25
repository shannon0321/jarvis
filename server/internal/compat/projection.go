package compat

func LegacyLook(name string) string {
	switch name {
	case "persona-visor":
		return "jarvis"
	case "persona-circuit":
		return "jarvis-circuit"
	case "persona-pixel":
		return "jarvis-pixel"
	case "persona-facet":
		return "jarvis-facet"
	case "persona-blob":
		return "jarvis-blob"
	}
	return name
}
