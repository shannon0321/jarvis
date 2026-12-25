package i18n

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// ExtensionStatusText renders only hub-owned extension status and validation text. Registry and host caches keep
// their canonical source text; extension-authored messages, manifest labels, logs and CLI output never call this.
func ExtensionStatusText(l Lang, text string) string { return extensionStatusText(l, text, 0) }

var extensionStatusTemplates = sync.OnceValue(func() []deploymentTemplate {
	return makeCatalogTemplates(func(key string) bool {
		return strings.HasPrefix(key, "extension-status.") && key != "extension-status.separator" ||
			strings.HasPrefix(key, "extension-version.") || strings.HasPrefix(key, "extension-identity.") || key == "hub-extensions.missing" ||
			key == "hub-extensions.socket_path_too_long" || key == "extension-market_git.git_missing" ||
			key == "extension-market_git.git_too_old" ||
			key == "extension-sandbox.probe_tmp" || key == "hub-extension_sandbox.start_blocked" ||
			strings.HasPrefix(key, "extension-source.") // why a source extension can't be checked or started here (#5639)
	})
})

func extensionStatusText(l Lang, text string, depth int) string {
	if text == "" || depth >= 16 {
		return text
	}
	for _, form := range extensionStatusTemplates() {
		match := form.pattern.FindStringSubmatch(text)
		if match == nil {
			continue
		}
		args := Args{}
		for i, name := range form.names {
			value := match[i+1]
			switch name {
			case "count":
				n, err := strconv.ParseInt(value, 10, 64)
				if err != nil {
					return text
				}
				args[name] = n
			case "why":
				args[name] = extensionStatusText(l, value, depth+1)
			case "err":
				if knownExtensionStatus(value, depth+1) {
					args[name] = extensionStatusText(l, value, depth+1)
				} else {
					args[name] = value
				}
			default:
				args[name] = value
			}
		}
		if form.key == "extension-status.not_found" {
			return T(l, "extension-status.missing_extension")
		}
		return T(l, form.key, args)
	}
	return text
}

// ExtensionFailureText separates unrecognized SDK/program diagnostics from a localized hub-owned summary.
func ExtensionFailureText(l Lang, text, fallback string) (string, string) {
	if text == "" {
		return "", ""
	}
	if knownExtensionStatus(text, 0) {
		return ExtensionStatusText(l, text), ""
	}
	return T(l, fallback), text
}

func knownExtensionStatus(text string, depth int) bool {
	if depth >= 16 {
		return false
	}
	for _, form := range extensionStatusTemplates() {
		match := form.pattern.FindStringSubmatch(text)
		if match == nil {
			continue
		}
		for i, name := range form.names {
			if name == "err" && !knownExtensionStatus(match[i+1], depth+1) {
				return false
			}
		}
		return true
	}
	return false
}

// localizeExtension visits only the known envelope slots in the detached response.
func localizeExtension(l Lang, body map[string]any) bool {
	changed := false
	for _, key := range []string{"extensions", "plugins", "operations", "bundle"} {
		list, _ := body[key].([]any)
		for _, item := range list {
			if child, ok := item.(map[string]any); ok && localizeExtension(l, child) {
				changed = true
			}
		}
	}
	for _, key := range []string{"operation", "preview"} {
		if child, ok := body[key].(map[string]any); ok && localizeExtension(l, child) {
			changed = true
		}
	}
	_, status := body["status"]
	_, steps := body["steps"]
	_, manifest := body["manifest"]
	_, market := body["spec"]
	if status || steps || market {
		fallback := "extension-status.failed"
		if steps {
			fallback = "extension-status.operation_failed"
		}
		if localizeFailure(l, body, "error", fallback) {
			changed = true
		}
	}
	list, _ := body["steps"].([]any)
	for _, item := range list {
		step, _ := item.(map[string]any)
		machines, _ := step["machines"].(map[string]any)
		failures, _ := machines["errors"].(map[string]any)
		details := map[string]string{}
		for id, value := range failures {
			if text, ok := value.(string); ok {
				summary, detail := ExtensionFailureText(l, text, "extension-status.operation_failed")
				if summary != text {
					failures[id], changed = summary, true
				}
				if detail != "" {
					details[id] = detail
				}
			}
		}
		if len(details) > 0 {
			machines["error_details"], changed = details, true
		}
	}
	if manifest || market {
		warnings, _ := body["warnings"].([]any)
		var details []string
		for i, value := range warnings {
			text, ok := value.(string)
			if !ok {
				continue
			}
			var summary string
			if market {
				var detail string
				summary, detail = ExtensionFailureText(l, text, "extension-status.market_warning")
				if detail != "" {
					if details == nil {
						details = make([]string, len(warnings))
					}
					details[i] = detail
				}
			} else {
				summary = ExtensionStatusText(l, text)
			}
			if summary != text {
				warnings[i], changed = summary, true
			}
		}
		if details != nil {
			body["warning_details"], changed = details, true
		}
		from, _ := body["rename_from"].(string)
		fields, _ := body["manifest"].(map[string]any)
		to, _ := fields["id"].(string)
		if from != "" && to != "" {
			notice := T(l, "extension-identity.confirmation", Args{"from": from, "to": to})
			if !slices.Contains(warnings, any(notice)) {
				body["warnings"], changed = append([]any{notice}, warnings...), true
			}
		}
	}
	return changed
}

func localizeFailure(l Lang, body map[string]any, key, fallback string) bool {
	text, _ := body[key].(string)
	summary, detail := ExtensionFailureText(l, text, fallback)
	if detail != "" {
		body[key+"_detail"] = detail
	}
	if summary != text {
		body[key] = summary
	}
	return summary != text || detail != ""
}

// ExtensionEvent applies the same projection to live and replayed events.
func ExtensionEvent(l Lang, raw []byte) []byte {
	return extensionEvent(l, raw, true)
}

func extensionEvent(l Lang, raw []byte, operations bool) []byte {
	value, _ := decodeResponse(raw)
	event, _ := value.(map[string]any)
	switch event["type"] {
	case "extension_operation":
		if !operations || !localizeExtension(l, event) {
			return raw
		}
	case "extension_auth":
		owned, marked := event["hub_auth_message"]
		if !marked {
			return raw
		}
		delete(event, "hub_auth_message")
		if owned == true {
			auth, _ := event["auth"].(map[string]any)
			localizeFailure(l, auth, "message", "extension-status.auth_failed")
		}
	default:
		return raw
	}
	out, _ := json.Marshal(event)
	return out
}
