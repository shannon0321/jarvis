package schedule

import (
	"embed"
	"strings"
)

// These are exact matches for previously shipped defaults kept in saved schedules.
//
//go:embed legacy_routines/*.txt
var legacyRoutines embed.FS

func FormerMorningRoutines() []string { return formerRoutines("morning") }
func FormerEveningRoutines() []string { return formerRoutines("evening") }

func formerRoutines(period string) []string {
	const directory = "legacy_routines"
	entries, err := legacyRoutines.ReadDir(directory)
	if err != nil {
		panic(err)
	}
	var former []string
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), period+"_") {
			continue
		}
		data, err := legacyRoutines.ReadFile(directory + "/" + entry.Name())
		if err != nil {
			panic(err)
		}
		former = append(former, strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"))
	}
	return former
}
