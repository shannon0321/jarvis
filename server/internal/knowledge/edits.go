package knowledge

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

type BodyEdit struct {
	Replace       string `json:"replace,omitempty"`
	With          string `json:"with,omitempty"`
	SetSection    string `json:"set_section,omitempty"`
	AddSection    string `json:"add_section,omitempty"` // a section the page has gets Body at its end
	DeleteSection string `json:"delete_section,omitempty"`
	After         string `json:"after,omitempty"` // where a new section goes
	Body          string `json:"body,omitempty"`
}

func applyBodyEdits(body string, edits []BodyEdit) (string, error) {
	for i, edit := range edits {
		operations := 0
		for _, value := range []string{edit.Replace, edit.SetSection, edit.AddSection, edit.DeleteSection} {
			if value != "" {
				operations++
			}
		}
		if operations != 1 || edit.After != "" && edit.AddSection == "" {
			return "", errors.New("each body edit requires exactly one operation")
		}
		var err error
		switch {
		case edit.Replace != "":
			switch n := strings.Count(body, edit.Replace); n {
			case 0:
				err = errors.New("the old text is not on the page; copy it exactly as the page has it")
			case 1:
				body = strings.Replace(body, edit.Replace, edit.With, 1)
			default:
				err = fmt.Errorf("the old text occurs %d times; include more of what surrounds it", n)
			}
		case edit.SetSection != "":
			body, err = replaceSection(body, edit.SetSection, edit.Body)
		case edit.DeleteSection != "":
			body, err = deleteSection(body, edit.DeleteSection)
		case edit.AddSection != "":
			body, err = addSection(body, edit.AddSection, edit.After, edit.Body)
		}
		if err != nil {
			return "", fmt.Errorf("edit %d of %d: %w", i+1, len(edits), err)
		}
	}
	return body, nil
}

func sectionSpan(body, heading string) (Section, int, error) {
	found, err := findSection(splitSections(body, 0), heading)
	if err != nil {
		return Section{}, 0, err
	}
	return found[0], found[len(found)-1].End, nil
}

func replaceSection(body, heading, replacement string) (string, error) {
	section, end, err := sectionSpan(body, heading)
	if err != nil {
		return "", err
	}
	lines := strings.Split(body, "\n")
	return strings.Join(lines[:section.Start], "\n") + "\n\n" + strings.TrimSpace(replacement) + "\n\n" +
		strings.Join(lines[end:], "\n"), nil
}

func deleteSection(body, heading string) (string, error) {
	section, end, err := sectionSpan(body, heading)
	if err != nil {
		return "", err
	}
	if section.Level == 1 {
		return "", errors.New("cannot delete the page title")
	}
	lines := strings.Split(body, "\n")
	return strings.Join(lines[:section.Start-1], "\n") + "\n" + strings.Join(lines[end:], "\n"), nil
}

func addSection(body, heading, after, text string) (string, error) {
	if heading == "" || strings.ContainsAny(heading, "\r\n") {
		return "", errors.New("a heading is one line; what goes under it is the text")
	}
	sections := splitSections(body, 0)
	if slices.ContainsFunc(sections, func(s Section) bool { return s.Heading == heading }) {
		return extendSection(body, heading, text)
	}
	lines := strings.Split(body, "\n")
	at := len(lines)
	if after != "" {
		_, end, err := sectionSpan(body, after)
		if err != nil {
			return "", err
		}
		at = end
	} else {
		for _, s := range sections {
			if hasEvidence([]Section{s}) {
				at = s.Start - 1
				break
			}
		}
	}
	before := strings.TrimRight(strings.Join(lines[:at], "\n"), "\r\n")
	tail := strings.TrimLeft(strings.Join(lines[at:], "\n"), "\r\n")
	return before + "\n\n## " + heading + "\n\n" + strings.TrimSpace(text) + "\n\n" + tail, nil
}

var listItem = lazyre.New(`^(?:[-*+]|[0-9]+[.)])\s`)

// blockOf is the kind of block a line belongs to, of those whose lines stand without a gap.
func blockOf(line string) string {
	switch line = strings.TrimSpace(line); {
	case strings.HasPrefix(line, "|"):
		return "table"
	case listItem.MatchString(line):
		return "list"
	}
	return ""
}

// extendSection adds text to the end of a section's own part, ahead of its subsections.
func extendSection(body, heading, text string) (string, error) {
	section, _, err := sectionSpan(body, heading)
	if err != nil {
		return "", err
	}
	lines := strings.Split(body, "\n")
	own := strings.TrimSpace(strings.Join(lines[section.Start-1:section.End], "\n"))
	text = strings.TrimSpace(text)
	gap := "\n\n"
	if block := blockOf(own[strings.LastIndex(own, "\n")+1:]); block != "" && block == blockOf(text) {
		gap = "\n" // the list or the table goes on
	}
	extended := []string{own + gap + text, ""}
	if section.End >= len(lines)-1 {
		extended = extended[:1] // the page ends here
	}
	return strings.Join(slices.Replace(lines, section.Start-1, section.End, extended...), "\n"), nil
}
