package hub

import (
	"encoding/json"
	"encoding/json/jsontext"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The manager's deployment reports (and saved errors) are canonical, not tied to the language at job start, and so
// are the notes nodes write on their engines (i18n.EngineText). Translate copies at the last boundary, including an
// old event replayed to a connection in a different language.
func localizedMachines(l i18n.Lang, machines []proto.Machine) []proto.Machine {
	out := append([]proto.Machine{}, machines...)
	for i := range out {
		out[i].DeployError = i18n.DeploymentText(l, out[i].DeployError)
		out[i].DeployReason = i18n.DeploymentText(l, out[i].DeployReason)
		out[i].Computer = i18n.ComputerStatus(l, out[i].Computer)
		out[i].Browser = i18n.BrowserStatus(l, out[i].Browser)
		out[i].Clipboard = i18n.ClipboardStatus(l, out[i].Clipboard)
	}
	return out
}

// Older and newer hubs can hand off status fields this build does not
// understand. Only decode the text owned by the localization boundary.
type replayStatus struct {
	Note string `json:"note,omitempty,case:strict"`
	Job  *struct {
		Step   string         `json:"step,omitempty,case:strict"`
		Error  string         `json:"error,omitempty,case:strict"`
		Fields jsontext.Value `json:",embed"`
	} `json:"job,omitempty,case:strict"`
	Fields jsontext.Value `json:",embed"`
}

func localizedMachineEvent(l i18n.Lang, raw []byte) []byte {
	var event struct {
		Machines []struct {
			DeployError  string        `json:"deploy_error,omitempty,case:strict"`
			DeployReason string        `json:"deploy_reason,omitempty,case:strict"`
			Computer     *replayStatus `json:"computer,omitempty,case:strict"`
			Browser      *replayStatus `json:"browser,omitempty,case:strict"`
			Clipboard    *struct {
				Reason     string         `json:"reason,omitempty,case:strict"`
				ReasonCode string         `json:"reason_code,omitempty,case:strict"`
				Fields     jsontext.Value `json:",embed"`
			} `json:"clipboard,omitempty,case:strict"`
			Fields jsontext.Value `json:",embed"`
		} `json:"machines,case:strict"`
		Fields jsontext.Value `json:",embed"`
	}
	if json.Unmarshal(raw, &event) != nil {
		return raw
	}
	changed := false
	set := func(field *string, value string) {
		if *field != value {
			*field, changed = value, true
		}
	}
	for i := range event.Machines {
		m := &event.Machines[i]
		set(&m.DeployError, i18n.DeploymentText(l, m.DeployError))
		set(&m.DeployReason, i18n.DeploymentText(l, m.DeployReason))
		for _, status := range []*replayStatus{m.Computer, m.Browser} {
			if status == nil {
				continue
			}
			set(&status.Note, i18n.ComputerText(l, status.Note))
			if job := status.Job; job != nil {
				set(&job.Step, i18n.ComputerText(l, job.Step))
				set(&job.Error, i18n.ComputerText(l, job.Error))
			}
		}
		if c := m.Clipboard; c != nil {
			clipboard := i18n.ClipboardStatus(l, &proto.MachineClipboard{Reason: c.Reason, ReasonCode: c.ReasonCode})
			set(&c.Reason, clipboard.Reason)
		}
	}
	if !changed {
		return raw
	}
	result, err := json.Marshal(event)
	if err != nil {
		return raw
	}
	return result
}

func localizedDeploymentError(l i18n.Lang, raw []byte) []byte {
	var body struct {
		Error  string         `json:"error,case:strict"`
		Fields jsontext.Value `json:",embed"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return raw
	}
	translated := i18n.DeploymentText(l, body.Error)
	if translated == body.Error {
		return raw
	}
	body.Error = translated
	result, err := json.Marshal(body)
	if err != nil {
		return raw
	}
	return result
}
