package machine

import (
	"bytes"
	"encoding/csv"
	"strings"
)

// parseWindowsCIMCSV parses PowerShell `Get-CimInstance Win32_Process | Select-Object Name,CommandLine | ConvertTo-Csv -NoTypeInformation`.
func parseWindowsCIMCSV(raw []byte) ([]storageProcEntry, bool) {
	cleaned := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	r := csv.NewReader(bytes.NewReader(cleaned))
	r.FieldsPerRecord = -1
	nameIdx, cmdIdx := -1, -1
	var out []storageProcEntry
	anyCmdline := false
	for {
		rec, err := r.Read()
		if err != nil {
			break
		}
		if len(rec) == 0 {
			continue
		}
		first := strings.TrimSpace(rec[0])
		if strings.HasPrefix(first, "#TYPE") {
			continue
		}
		if nameIdx < 0 {
			for i, h := range rec {
				switch strings.ToLower(strings.TrimSpace(h)) {
				case "name":
					nameIdx = i
				case "commandline":
					cmdIdx = i
				}
			}
			if nameIdx >= 0 {
				continue
			}
			return nil, false
		}
		var nameVal, cmdVal string
		if nameIdx < len(rec) {
			nameVal = strings.TrimSpace(rec[nameIdx])
		}
		if cmdIdx >= 0 && cmdIdx < len(rec) {
			cmdVal = strings.TrimSpace(rec[cmdIdx])
		}
		var args []string
		if cmdVal != "" {
			args = splitStorageCmdline(cmdVal, "\"")
		}
		comm := storageCmdTokenExe(nameVal)
		if comm == "" && len(args) > 0 {
			comm = storageCmdTokenExe(args[0])
		}
		if comm == "" && len(args) == 0 {
			continue
		}
		hasCmd := len(args) > 0
		if hasCmd {
			anyCmdline = true
		}
		out = append(out, storageProcEntry{
			comm:         comm,
			args:         args,
			cmdlineKnown: hasCmd,
		})
	}
	return out, anyCmdline
}

// parseTasklistCSV parses `tasklist /FO CSV /NH` output on Windows, stripping `.exe` suffixes.
func parseTasklistCSV(raw []byte) []storageProcEntry {
	var out []storageProcEntry
	r := csv.NewReader(bytes.NewReader(raw))
	r.FieldsPerRecord = -1
	for {
		rec, err := r.Read()
		if err != nil {
			break
		}
		if len(rec) == 0 {
			continue
		}
		name := storageCmdTokenExe(rec[0])
		if name != "" {
			out = append(out, storageProcEntry{comm: name})
		}
	}
	return out
}
