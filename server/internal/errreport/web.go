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
	if r.Source != wire.ErrorSourceWeb || r.Kind != wire.ErrorKindException ||
		(mechanism != "page_boundary" && mechanism != "row_boundary") || !idPattern.MatchString(r.ID) {
		return wire.ErrorReport{}, "", false
	}
	switch category {
	case "chunk_load", "null_access", "react_render", "render":
	default:
		return wire.ErrorReport{}, "", false
	}
	stack := webStack(r.Exceptions)
	return wire.ErrorReport{
		ID: r.ID, Fingerprint: mechanism + ":" + category + stack, Message: category,
		Tags: map[string]string{"mechanism": mechanism},
	}, stack, true
}

func webStack(exceptions []wire.ErrorException) string {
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
		if !f.InApp || !webAssetPath.MatchString(f.File) || f.Line < 1 || f.Line > 99_999_999 || f.Column < 1 || f.Column > 99_999_999 {
			continue
		}
		where := fmt.Sprintf("%s:%d:%d", f.File, f.Line, f.Column)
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
