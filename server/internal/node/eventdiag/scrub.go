package eventdiag

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/errreport"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// longRun: a raw event's long unbroken run is dropped whatever it holds, letters only included.
var longRun = lazyre.New(`[a-zA-Z0-9+/_-]{32,}={0,2}`)

var common = errreport.NewScrubber()

func scrub(raw string) string {
	raw = common.Text(strings.ToValidUTF8(raw, ""))
	return clipUTF8(longRun.ReplaceAllString(raw, errreport.Redacted), excerptLimit)
}
