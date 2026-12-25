package modelcatalog

import (
	"cmp"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// SeriesRule describes how a native catalog encodes related versions.
type SeriesRule struct {
	Pattern        string   `json:"pattern"`
	Label          string   `json:"label"`
	Key            string   `json:"key"`
	Ranks          []string `json:"ranks,omitempty"`
	VersionedLabel bool     `json:"versioned_label,omitempty"`

	re *regexp.Regexp // Pattern, compiled once when engines.json loads (Policy.compile)
}

// CompactNameRule projects a catalog display name for narrow controls.
type CompactNameRule struct {
	Pattern string `json:"pattern"`
	Label   string `json:"label"`

	re *regexp.Regexp // Pattern, compiled once when engines.json loads (Policy.compile)
}

func applyCompactNames(rows []proto.AgentModel, rules []CompactNameRule) {
	for _, rule := range rules {
		pattern := rule.re
		for i := range rows {
			row := &rows[i]
			if row.CompactName != "" {
				continue
			}
			match := pattern.FindStringSubmatchIndex(row.Name)
			if match != nil {
				row.CompactName = strings.TrimSpace(string(pattern.ExpandString(nil, rule.Label, row.Name, match)))
			}
		}
	}
}

func applySeries(rows []proto.AgentModel, rules []SeriesRule, versionedOnly bool) {
	for _, rule := range rules {
		if versionedOnly && !rule.VersionedLabel {
			continue
		}
		pattern := rule.re
		for i := range rows {
			row := &rows[i]
			if row.Series != nil && !rule.VersionedLabel {
				continue
			}
			id := strings.ToLower(cmp.Or(row.Resolved, row.ID))
			if _, short, ok := strings.Cut(id, "/"); ok {
				id = short
			}
			match := pattern.FindStringSubmatchIndex(id)
			if match == nil {
				continue
			}
			expand := func(value string) string { return string(pattern.ExpandString(nil, value, id, match)) }
			versionText := expand("$version")
			if rule.VersionedLabel && versionText != "" {
				tier, family := expand("$tier"), expand(rule.Label)
				version := strings.ReplaceAll(versionText, "-", ".")
				row.Name = versionedSeriesLabel(row.Name, tier, family, version)
				row.CompactName = versionedSeriesLabel(row.CompactName, tier, family, version)
			}
			if row.Series != nil {
				continue
			}
			var version []int
			for part := range strings.FieldsFuncSeq(versionText, func(r rune) bool { return r == '.' || r == '-' }) {
				n, _ := strconv.Atoi(part)
				version = append(version, n)
			}
			key, label := expand(rule.Key), strings.TrimSpace(expand(rule.Label))
			labelWords := strings.FieldsFunc(label, func(r rune) bool { return r == '-' || r == ' ' })
			for j, word := range labelWords {
				labelWords[j] = string(unicode.ToUpper([]rune(word)[0])) + string([]rune(word)[1:])
			}
			series := &proto.ModelSeries{Key: key, Label: strings.Join(labelWords, " "), Version: version}
			for rank, name := range rule.Ranks {
				if key == name {
					series.Rank = new(rank)
					break
				}
			}
			row.Series = series
		}
	}
}

func versionedSeriesLabel(name, tier, family, version string) string {
	if bare := strings.TrimSpace(name); bare != "" && (strings.EqualFold(bare, tier) || strings.EqualFold(bare, family)) {
		return bare + " " + version
	}
	return name
}
