package mcpclient

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
)

func TestToolResultCapsApplyAcrossAllContent(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("a", maxTextBytes/2)
	image := base64.StdEncoding.EncodeToString(make([]byte, maxImageBytes/2))
	imageBlock := `{"type":"image","mimeType":"image/png","data":"` + image + `"}`
	textBlock := `{"type":"text","text":"` + text + `"}`
	for _, scenario := range []struct {
		name   string
		blocks string
		tail   string
		want   error
	}{
		{"exact text", textBlock + "," + textBlock, "", nil},
		{"oversized text", textBlock + "," + textBlock, `,"structuredContent":{"demo":true}`, ErrLimit},
		{"oversized structured content", "", `,"structuredContent":{"demo":"` + text + text + `"}`, ErrLimit},
		{"exact decoded images", imageBlock + "," + imageBlock, "", nil},
		{"oversized decoded images", imageBlock + "," + imageBlock + `,{"type":"image","data":"AA=="}`, "", ErrLimit},
		{"invalid base64", `{"type":"image","data":"!!!!"}`, "", ErrProtocol},
		{"duplicate payload field", `{"type":"text","text":"` + text + text + `a","text":"demo"}`, "", ErrProtocol},
		{"null text", `{"type":"text","text":null}`, "", ErrProtocol},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, p, _ := stdioPair(t)
				initializeStdio(t, c, p)
				call := async(func() (ToolResult, error) { return c.CallTool(t.Context(), "demo", nil, nil) })
				req := p.recv("tools/call")
				p.result(req.ID, `{"content":[`+scenario.blocks+`]`+scenario.tail+"}")
				got := <-call
				if !errors.Is(got.err, scenario.want) || errors.Is(got.err, ErrAmbiguousOutcome) != (scenario.want != nil) {
					t.Fatalf("got %v, want %v and ambiguous on rejection", got.err, scenario.want)
				}
				if got.err != nil && (got.value.Content != nil || got.value.StructuredContent != nil) {
					t.Fatal("limit exposed partial output")
				}
			})
		})
	}
}
