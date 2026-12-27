package contextpolicy

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestContextPolicyInheritanceAndRevision(t *testing.T) {
	t.Parallel()
	window, compact, lower := 1000000, 367000, 230000
	capability := &proto.ModelContextCapability{Contract: "fixture", Version: "1.0.0", Evidence: "fixture",
		Windows:     []proto.ContextWindowChoice{{Tokens: window, NativeModel: "example[1m]", UsableTokens: 950000}},
		AutoCompact: &proto.ContextTokenRange{Min: 100000, Max: 937000}, MeterBasis: BasisTotal,
		Efforts: []string{"high"}, Defaults: &proto.ContextPolicy{AutoCompactTokens: &lower}}
	b, err := Bind("example", "model", "high", "r1", capability,
		Layer{Policy: &proto.ContextPolicy{AutoCompactTokens: &compact}, Source: Override},
		Layer{Policy: &proto.ContextPolicy{ContextWindowTokens: &window}, Source: TierDefault})
	if err != nil {
		t.Fatal(err)
	}
	if *b.Policy.AutoCompactTokens != compact || *b.Policy.ContextWindowTokens != window ||
		b.WindowSource != TierDefault || b.AutoCompactSource != Override || b.WindowChoice.NativeModel != "example[1m]" {
		t.Fatalf("resolved context = %+v", b)
	}
	if err := Verify(b, "example", "model", "high", "r1", capability); err != nil {
		t.Fatal(err)
	}
	if code, _ := ErrorDetails(Verify(b, "example", "model", "high", "r2", capability)); code != StaleBinding {
		t.Fatalf("stale code = %q", code)
	}
	capability.MeterBasis = "body_after_prefix"
	if _, err := Bind("example", "model", "high", "r2", capability, Layer{Policy: &b.Policy}); err == nil {
		t.Fatal("accepted a threshold with a different meter basis")
	} else if code, _ := ErrorDetails(err); code != Unsupported {
		t.Fatalf("incompatible basis = %v", err)
	}
}

func TestContextPolicyRejectsMalformedAndUnverifiedValues(t *testing.T) {
	t.Parallel()
	for _, json := range []string{`{"context_window_tokens":0}`, `{"auto_compact_tokens":""}`, `{"auto_compact_tokens":0.5}`} {
		if _, err := Decode([]byte(json)); err == nil {
			t.Fatalf("accepted %s", json)
		} else if code, _ := ErrorDetails(err); code != OutOfRange {
			t.Fatalf("%s refusal = %v", json, err)
		}
	}
	p, err := Decode([]byte(`{"context_window_tokens":1000000}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Bind("example", "model", "high", "r1", nil, Layer{Policy: p, Source: Override}); err == nil {
		t.Fatal("accepted a value without native evidence")
	} else if code, _ := ErrorDetails(err); code != Unverified {
		t.Fatalf("missing evidence = %v", err)
	}
}
