// Package artifactwatch keeps the delivery artefacts of an accepted to-do under observation until they are terminal.
// Acceptance does not end a pull or merge request: review, checks and the merge go on afterwards. Each delivery-role
// request link that is still open when its to-do is accepted gets a system-owned watch whose lifetime is the link's
// (merged, closed, or its deadline), never the to-do's. The watch probes through a command the node owner configured,
// given the link's identifiers as arguments, so no code host is built in; a change of what it reports is told once to
// the conversation that dispatched the to-do.
package artifactwatch

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/repositorywire"
)

const (
	// ProbeCommand is the PERSONA_WATCH_COMMANDS name of the program that reads one link's state. It is run with the
	// link's kind, number and canonical URL as its last three arguments and prints {"artifact": State}.
	ProbeCommand = nodeproto.DeliveryLinkCommand
	// Lifetime bounds a watch: a request still open a week after acceptance is left to the people working on it.
	Lifetime = 7 * 24 * time.Hour
	// probeOutput is where the program's output holds the link's State.
	probeOutput = "/artifact"
)

// Link is one delivery-role pull or merge request link.
type Link struct {
	Kind, Number, URL string
}

// State is what the probe program reports of one link.
type State struct {
	// State is open, merged or closed; merged and closed end the watch.
	State string `json:"state"`
	// Review, Checks and Head are the program's words for the review decision, the checks' outcome and the head
	// commit: any change of them is told.
	Review string `json:"review,omitempty"`
	Checks string `json:"checks,omitempty"`
	Head   string `json:"head,omitempty"`
}

// Terminal: the link will not change again.
func (s State) Terminal() bool { return s.State == "merged" || s.State == "closed" }

// Links are the delivery-role pull and merge request links of a to-do's repositories, once each, in order.
func Links(repos []repositorywire.TaskRepository) []Link {
	var out []Link
	seen := map[string]bool{}
	for _, repo := range repos {
		for _, l := range repo.Links {
			role, _ := repositorywire.NormalizeLinkRole(l.Role)
			url := strings.TrimSpace(l.CanonicalURL)
			if l.Kind != "pull_request" || role != repositorywire.LinkRoleDelivery || url == "" || seen[strings.ToLower(url)] {
				continue
			}
			seen[strings.ToLower(url)] = true
			out = append(out, Link{Kind: l.Kind, Number: l.Number, URL: url})
		}
	}
	return out
}

// Probe is the node probe that reads link's state.
func Probe(l Link) proto.ConditionProbe {
	return proto.ConditionProbe{Kind: "command", Command: ProbeCommand, Pointer: probeOutput, Args: []string{l.Kind, l.Number, l.URL}}
}

// Read is the State a probe sample reports; false when the program did not answer with one.
func Read(sample proto.ConditionSample) (State, bool) {
	var s State
	if sample.State != "exit:0" || json.Unmarshal([]byte(sample.Value), &s) != nil {
		return State{}, false
	}
	switch s.State {
	case "open", "merged", "closed":
		return s, true
	}
	return State{}, false
}

// Open: sample reports a link that is neither merged nor closed, so a watch of it has something to wait for.
func Open(sample proto.ConditionSample) bool {
	s, ok := Read(sample)
	return ok && !s.Terminal()
}

// IssueLinks are the canonical URLs of the issue links of a to-do's repositories, of any role, once each, in order.
func IssueLinks(repos []repositorywire.TaskRepository) []string {
	var out []string
	seen := map[string]bool{}
	for _, repo := range repos {
		for _, l := range repo.Links {
			url := strings.TrimSpace(l.CanonicalURL)
			if l.Kind == "issue" && url != "" && !seen[strings.ToLower(url)] {
				seen[strings.ToLower(url)] = true
				out = append(out, url)
			}
		}
	}
	return out
}
