package knowledge

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

var parBreak = lazyre.New(`\n\s*\n`)

// retrievalSections are the parts of a page a search can point at. Each keeps the heading it has in
// the page, which is what a reader opens it by; parts of a long section differ in their lines.
func retrievalSections(p sourcePage) []Section {
	var sections []Section
	for _, section := range p.Sections {
		if section.Level == 1 && section.Heading == p.Metadata.Title && len(p.Sections) > 1 {
			if body := strings.Join(strings.Fields(sectionBody(section)), " "); body == "" || body == p.Metadata.Summary {
				continue // the title and the summary: every section of the page carries them already
			}
		}
		if section.Heading == "" {
			section.Heading = p.Metadata.Title
		}
		section.Text = strings.TrimSpace(section.Text)
		sections = append(sections, splitLongSection(section)...)
	}
	return sections
}

// sectionBody is a section's text below its heading.
func sectionBody(s Section) string {
	first, rest, _ := strings.Cut(strings.TrimSpace(s.Text), "\n")
	if s.Level == 0 || !strings.HasPrefix(first, "#") || !strings.Contains(first, s.Heading) {
		return s.Text
	}
	return strings.TrimSpace(rest)
}

func splitLongSection(s Section) []Section {
	if len([]rune(s.Text)) <= 4000 {
		return []Section{s}
	}
	paragraphs := parBreak.Split(s.Text, -1)
	pieces := []Section{}
	start, end := s.Start, s.Start
	var pending []string
	length := 0
	flush := func(last int) {
		text := []rune(strings.TrimSpace(strings.Join(pending, "\n\n")))
		if len(text) == 0 {
			return
		}
		for i := 0; i < len(text); i += 2760 {
			stop := len(text)
			if len(text) > 4000 {
				stop = min(stop, i+3000)
			}
			n := s
			n.Start, n.End, n.Text = start, max(start, last), string(text[i:stop])
			pieces = append(pieces, n)
			if len(text) <= 4000 {
				break
			}
		}
	}
	for _, paragraph := range paragraphs {
		size := len([]rune(paragraph))
		if len(pending) > 0 && length+size > 3000 {
			flush(end)
			pending = nil
			length = 0
			start = end + 1
		}
		pending = append(pending, paragraph)
		length += size
		end += strings.Count(paragraph, "\n") + 2
	}
	flush(s.End)
	return pieces
}
