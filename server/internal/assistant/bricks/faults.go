package bricks

import (
	"errors"
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/pasteparse"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A refused document names every fault at once (assistantwire.ValidationReport). The messages of the checks it runs
// may quote what the document holds, so each is scrubbed first: a report never carries a secret, a value or an argument.

// invalid is a refused document: its first fault and every one.
type invalid struct {
	first  error
	issues []assistantwire.ValidationIssue
}

func (e *invalid) Error() string { return e.first.Error() }

// ValidationIssues are the document's faults (assistantwire.InvalidDocument).
func (e *invalid) ValidationIssues() []assistantwire.ValidationIssue { return e.issues }

// faults collects a document's faults; err is nil while there is none.
type faults struct{ invalid }

// add records err at path, and the issues it carries under path when it names them itself.
func (f *faults) add(path string, err error) {
	clean := scrubbed(i18n.English(err))
	if f.first == nil {
		f.first = errors.New(clean)
	}
	if named := assistantwire.ValidationIssues(err); named != nil {
		for _, issue := range named {
			issue.Path = path + issue.Path[1:] // both begin at $
			f.put(issue)
		}
		return
	}
	f.put(assistantwire.ValidationIssue{Path: path, Issue: clean})
}

func (f *faults) put(issue assistantwire.ValidationIssue) {
	if f.first == nil {
		f.first = fmt.Errorf("%s: %s", issue.Path, issue.Issue)
	}
	if len(f.issues) < assistantwire.MaxValidationIssues {
		f.issues = append(f.issues, issue)
	}
}

func (f *faults) err() error {
	if f.first == nil {
		return nil
	}
	return &f.invalid
}

var (
	quotedValue    = lazyre.New(`"(?:[^"\\]|\\.)*"`)
	quotedProgram  = lazyre.New(`command "(?:[^"\\]|\\.)*"`)
	decodedNumber  = lazyre.New(`number -?[0-9][0-9.eE+-]*`)
	identifierLike = lazyre.New(`^[A-Za-z0-9_./-]{1,64}$`)
)

// scrubbed is a check's message without what it may have quoted: a program, a number, or anything but a plain name.
func scrubbed(message string) string {
	message = quotedProgram.ReplaceAllString(message, "command")
	message = quotedValue.ReplaceAllStringFunc(message, func(quoted string) string {
		if value := quoted[1 : len(quoted)-1]; identifierLike.MatchString(value) && !pasteparse.SecretValue(value) {
			return quoted
		}
		return `"…"`
	})
	return decodedNumber.ReplaceAllString(message, "number")
}

// refused is the answer to a document with faults: the report, for a dry run; else the first fault and the report, as
// an error. ok is false for any other error.
func refused(key string, dryRun bool, err error) (result proto.ToolResult, ok bool) {
	issues := assistantwire.ValidationIssues(err)
	if issues == nil {
		return proto.ToolResult{}, false
	}
	out := "receipt: " + marshal(struct {
		DryRun bool `json:"dry_run,omitempty"`
		assistantwire.ValidationReport
	}{dryRun, assistantwire.NewValidationReport(key, issues)})
	if dryRun {
		return proto.TextResult(out, false), true
	}
	return proto.TextResult(scrubbed(i18n.English(err))+"\n"+out, true), true
}
