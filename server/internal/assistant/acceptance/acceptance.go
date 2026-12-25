// Package acceptance is the pure logic of typed acceptance: checks a to-do declares on its criteria and the hub runs
// itself, the results they leave, and the gates every acceptance passes. It runs a check through the channels the
// caller gives it, takes a clock, keeps no state and imports neither the assistant root nor a sibling domain.
package acceptance

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/todorecord"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// KindHTTP checks the response to an HTTP GET.
const KindHTTP = todorecord.CheckHTTP

type Check = todorecord.Check

// Declared is a check as a tool call names it: by the criterion's one-based number.
type Declared = assistantwire.AcceptanceCheckDeclaration

// MostChecks is the most checks a to-do keeps.
const MostChecks = 12

// Declare turns what a call declared on doneWhen into checks with the criteria's text, or refuses with one sentence.
func Declare(doneWhen []string, in []Declared) ([]Check, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > MostChecks {
		return nil, fmt.Errorf("checks: at most %d checks", MostChecks)
	}
	out := make([]Check, 0, len(in))
	for i, d := range in {
		d.Kind, d.Arg = strings.TrimSpace(d.Kind), strings.TrimSpace(d.Arg)
		switch {
		case d.Criterion < 1 || d.Criterion > len(doneWhen):
			return nil, fmt.Errorf("checks[%d]: criterion %d is not a number from 1 to %d", i+1, d.Criterion, len(doneWhen))
		case d.Kind != KindHTTP:
			return nil, fmt.Errorf("checks[%d]: kind must be http", i+1)
		default:
			if _, err := ParseHTTP(d.Arg); err != nil {
				return nil, fmt.Errorf("checks[%d]: %w", i+1, err)
			}
		}
		c := Check{Criterion: doneWhen[d.Criterion-1], Kind: d.Kind, Arg: d.Arg}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out, nil
}

// Apply is the checks a ledger keeps after a call declared in on doneWhen as by: current when it declared none, else
// what Declare and Merge make of it, or the refusal.
func Apply(doneWhen []string, current []Check, in []Declared) ([]Check, error) {
	added, err := Declare(doneWhen, in)
	if err != nil || len(added) == 0 {
		return current, err
	}
	return Merge(doneWhen, current, added)
}

// Merge is the checks a ledger keeps after added were declared on doneWhen: the criteria added names get exactly the
// added checks, the others keep theirs, and a check of a criterion that is not in doneWhen goes. A result of more than
// MostChecks is refused with its count: nothing is cut.
func Merge(doneWhen []string, current, added []Check) ([]Check, error) {
	named := map[string]bool{}
	for _, c := range added {
		named[c.Criterion] = true
	}
	out := slices.Clone(Align(doneWhen, current))
	out = slices.DeleteFunc(out, func(c Check) bool { return named[c.Criterion] })
	out = append(out, added...)
	if len(out) > MostChecks {
		return nil, fmt.Errorf("checks: this would leave %d checks on the to-do, at most %d (declaring on a criterion replaces its checks)", len(out), MostChecks)
	}
	return out, nil
}

// Covered says every criterion has a declared check. A to-do with no criteria is not covered: nothing is typed.
func Covered(doneWhen []string, checks []Check) bool {
	if len(doneWhen) == 0 {
		return false
	}
	for _, text := range doneWhen {
		if !slices.ContainsFunc(checks, func(c Check) bool { return c.Criterion == text }) {
			return false
		}
	}
	return true
}

// HTTPSpec is what an http check expects.
type HTTPSpec struct {
	URL      string
	Status   int    // 200 when the arg gives none
	Contains string // text the body must contain; "" for none
}

const maxContains = 200

// ParseHTTP reads an http check's arg: the URL, then optionally the expected status, then optionally text the body
// must contain (the rest of the arg).
func ParseHTTP(arg string) (HTTPSpec, error) {
	rest := strings.TrimSpace(arg)
	raw, rest, _ := strings.Cut(rest, " ")
	u, err := url.Parse(raw)
	switch {
	case raw == "" || err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https":
		return HTTPSpec{}, errors.New("an http check's arg starts with an http or https URL, then optionally the expected status and text the body must contain")
	case u.User != nil:
		return HTTPSpec{}, errors.New("an http check sends no credentials: leave them out of the URL")
	case len(raw) > 2000:
		return HTTPSpec{}, errors.New("an http check's URL is at most 2000 characters")
	}
	spec := HTTPSpec{URL: raw, Status: 200}
	rest = strings.TrimSpace(rest)
	if field, tail, _ := strings.Cut(rest, " "); field != "" {
		if n, err := strconv.Atoi(field); err == nil {
			if n < 100 || n > 599 {
				return HTTPSpec{}, errors.New("an http check's expected status is from 100 to 599")
			}
			spec.Status, rest = n, strings.TrimSpace(tail)
		}
	}
	if utf8.RuneCountInString(rest) > maxContains {
		return HTTPSpec{}, fmt.Errorf("an http check's text is at most %d characters", maxContains)
	}
	spec.Contains = rest
	return spec, nil
}

func Align(doneWhen []string, checks []Check) []Check {
	return todorecord.AlignChecks(doneWhen, checks)
}
