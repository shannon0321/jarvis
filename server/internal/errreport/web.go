package errreport

import (
	"fmt"
	"strings"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

var (
	webAssetPath = lazyre.New(`^/assets/[A-Za-z0-9_.-]{1,100}-[A-Za-z0-9_-]{8,32}\.js$`)
	webFunction  = lazyre.New(`^[$A-Za-z_][$A-Za-z0-9_.]{0,79}$`)
)

// LocalWebSummary builds the bounded record the local sink can count and log. Script locations are revalidated
// independently of the browser. Exception text and component frames never enter the journal.
func LocalWebSummary(r wire.ErrorReport) (wire.ErrorReport, string, bool) {
	category, mechanism := r.Tags["category"], r.Tags["mechanism"]
	if r.Source != wire.ErrorSourceWeb || !idPattern.MatchString(r.ID) {
		return wire.ErrorReport{}, "", false
	}
	switch r.Kind {
	case wire.ErrorKindException:
		switch mechanism {
		case "page_boundary", "row_boundary", "onerror", "unhandledrejection":
		default:
			return wire.ErrorReport{}, "", false
		}
		switch category {
		case "chunk_load", "null_access", "react_render", "render", "uncaught", "rejection":
		default:
			return wire.ErrorReport{}, "", false
		}
	case wire.ErrorKindAnr:
		switch mechanism {
		case "longtask", "long-animation-frame", "freeze":
		default:
			return wire.ErrorReport{}, "", false
		}
		switch category {
		case "freeze_250ms", "freeze_500ms", "freeze_1s", "freeze_2s", "freeze_5s":
		default:
			return wire.ErrorReport{}, "", false
		}
	default:
		return wire.ErrorReport{}, "", false
	}
	stack := webStack(r.Kind, r.Exceptions)
	if mechanism == "onerror" {
		var detail string
		if n := len(r.Exceptions); n > 0 {
			switch name := r.Exceptions[n-1].Type; name {
			case "Error", "TypeError", "ReferenceError", "RangeError", "SyntaxError", "URIError", "EvalError", "DOMException":
				detail = " type=" + name
			}
		}
		switch reason := r.Tags["reason"]; reason {
		case "resize_observer_loop", "not_callable", "not_defined", "stack_overflow", "dom_mutation", "other":
			detail += " reason=" + reason
		}
		stack = detail + stack
	}
	return wire.ErrorReport{
		ID: r.ID, Fingerprint: mechanism + ":" + category + stack, Message: category,
		Tags: map[string]string{"mechanism": mechanism},
	}, stack, true
}

func webStack(kind string, exceptions []wire.ErrorException) string {
	if len(exceptions) == 0 {
		return ""
	}
	inner := exceptions[len(exceptions)-1]
	if inner.Type == "ComponentStack" {
		return ""
	}
	var locations []string
	for i := len(inner.Frames) - 1; i >= 0 && len(locations) < 5; i-- {
		f := inner.Frames[i]
		if !f.InApp || !webAssetPath.MatchString(f.File) {
			continue
		}
		var where string
		if kind == wire.ErrorKindAnr && f.Line == 0 && f.Column == 0 {
			where = f.File
		} else {
			if f.Line < 1 || f.Line > 99_999_999 || f.Column < 1 || f.Column > 99_999_999 {
				continue
			}
			where = fmt.Sprintf("%s:%d:%d", f.File, f.Line, f.Column)
		}
		if webFunction.MatchString(f.Function) {
			where = f.Function + " " + where
		}
		locations = append(locations, where)
	}
	if len(locations) == 0 {
		return ""
	}
	return " stack=[" + strings.Join(locations, ", ") + "]"
}
