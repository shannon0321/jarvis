package sessions

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const carbonModel = "gemini-4-carbon"

func TestNormalizeSessionRowModel(t *testing.T) {
	t.Parallel()
	t.Run("a gateway's routed echo stays whole for display even when the launcher declares the bare id", func(t *testing.T) {
		for _, echoed := range []string{
			"passthrough/route-gemini-4-carbon/" + carbonModel,
			"route-a/" + carbonModel,
			"cursor/" + carbonModel,
			"group/auto-large",
			"gateway/echo",
		} {
			s := &proto.Session{SessionID: "s", Launcher: "gw", Model: echoed}
			NormalizeRowModel(s)
			if s.Model != echoed {
				t.Fatalf("model = %q, want verbatim %q", s.Model, echoed)
			}
			noLauncher := &proto.Session{SessionID: "s2", Model: echoed}
			NormalizeRowModel(noLauncher)
			if noLauncher.Model != echoed {
				t.Fatalf("no-launcher model = %q, want verbatim %q", noLauncher.Model, echoed)
			}
		}
	})

	t.Run("trims white space and clears bracketed placeholders across row kinds", func(t *testing.T) {
		NormalizeRowModel(nil)

		s := &proto.Session{SessionID: "s", SourceKind: proto.SourceRuntime, Launcher: "gw", Model: "  route/" + carbonModel + "  "}
		NormalizeRowModel(s)
		if s.Model != "route/"+carbonModel {
			t.Fatalf("runtime model = %q", s.Model)
		}

		for _, placeholder := range []string{"<synthetic>", "  <synthetic>  ", "<none>"} {
			for _, kind := range []string{"", proto.SourceRuntime} {
				row := &proto.Session{SessionID: "s", SourceKind: kind, Model: placeholder}
				NormalizeRowModel(row)
				if row.Model != "" {
					t.Fatalf("kind=%q placeholder=%q -> %q, want empty", kind, placeholder, row.Model)
				}
			}
		}
	})
}
