package contextpolicy

import (
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestContextPolicyLegacyLauncherDeclarationsRemainIndependent(t *testing.T) {
	legacy := LegacyContext(proto.ManagedLauncher{MaxContext: 400000, CompactWindow: 550000})
	b, err := Bind("fixture", "model", "", "catalog-revision", nil, legacy)
	if err != nil || b == nil || !Empty(&b.Policy) || b.LegacyContext.MaxContext != 400000 || b.LegacyContext.CompactWindow != 550000 {
		t.Fatalf("legacy binding = %+v, err = %v", b, err)
	}
	if err := Verify(b, "fixture", "model", "", "catalog-revision", nil, legacy); err != nil {
		t.Fatal(err)
	}
	next := *legacy
	next.CompactWindow++
	if code, _ := ErrorDetails(Verify(b, "fixture", "model", "", "catalog-revision", nil, &next)); code != StaleBinding {
		t.Fatalf("changed legacy declaration = %q, want %q", code, StaleBinding)
	}
}

func TestContextPolicyInheritanceAndRevision(t *testing.T) {
	t.Parallel()
	window, compact, lower := 1000000, 367000, 230000
	capability := &proto.ModelContextCapability{Contract: "fixture", Version: "1.0.0", Evidence: "fixture",
		Windows:     []proto.ContextWindowChoice{{Tokens: window, NativeModel: "example[1m]", UsableTokens: 950000}},
		AutoCompact: &proto.ContextTokenRange{Min: 100000, Max: 937000}, MeterBasis: BasisTotal,
		Efforts: []string{"high"}, Defaults: &proto.ContextPolicy{AutoCompactTokens: &lower}}
	b, err := Bind("example", "model", "high", "r1", capability, nil,
		Layer{Policy: &proto.ContextPolicy{AutoCompactTokens: &compact}, Source: Override},
		Layer{Policy: &proto.ContextPolicy{ContextWindowTokens: &window}, Source: TierDefault})
	if err != nil {
		t.Fatal(err)
	}
	if *b.Policy.AutoCompactTokens != compact || *b.Policy.ContextWindowTokens != window ||
		b.WindowSource != TierDefault || b.AutoCompactSource != Override || b.WindowChoice.NativeModel != "example[1m]" {
		t.Fatalf("resolved context = %+v", b)
	}
	if err := Verify(b, "example", "model", "high", "r1", capability, nil); err != nil {
		t.Fatal(err)
	}
	if code, _ := ErrorDetails(Verify(b, "example", "model", "high", "r2", capability, nil)); code != StaleBinding {
		t.Fatalf("stale code = %q", code)
	}
	capability.MeterBasis = "body_after_prefix"
	if _, err := Bind("example", "model", "high", "r2", capability, nil, Layer{Policy: &b.Policy}); err == nil {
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
	if _, err := Bind("example", "model", "high", "r1", nil, nil, Layer{Policy: p, Source: Override}); err == nil {
		t.Fatal("accepted a value without native evidence")
	} else if code, _ := ErrorDetails(err); code != Unverified {
		t.Fatalf("missing evidence = %v", err)
	}
}

func TestContextPolicyToolInputRejectsUnknownMembersAndRPCReadsPastThem(t *testing.T) {
	t.Parallel()
	const raw = `{"context_window_tokens":400000,"Auto_Compact_Tokens":300000}`
	_, err := Decode(json.RawMessage(raw))
	code, details := ErrorDetails(err)
	var got detail
	if err := json.Unmarshal(details, &got); err != nil || code != Unsupported || got.Field != "Auto_Compact_Tokens" {
		t.Fatalf("strict refusal = %q, %s", code, details)
	}
	window := 400000
	binding := &proto.LaunchBinding{Policy: proto.ContextPolicy{ContextWindowTokens: &window}}
	compatible := json.RawMessage(`{"context_window_tokens":400000,"future_tokens":300000}`)
	if err := VerifyRequest(compatible, binding); err != nil {
		t.Fatalf("compatible RPC policy: %v", err)
	}
	if code, _ := ErrorDetails(VerifyRequest(compatible, &proto.LaunchBinding{})); code != StaleBinding {
		t.Fatalf("RPC with a mismatched binding = %q", code)
	}
}
