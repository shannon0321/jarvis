package admission

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestSmallMachineLimitsRequireFreshEvidence(t *testing.T) {
	now := time.Unix(100, 0)
	m := &proto.Machine{System: &proto.System{Cores: 4}}
	sample := &proto.MetricSample{T: 69, MemTotal: 8 << 30, MemUsed: 5 << 30, SwapUsed: 6 << 30}
	if _, _, why := New(now, m, sample); why == nil || why.Key != "assistant-tasks.admission_stale" {
		t.Fatal(why)
	}
	sample.T = now.Unix()
	for _, c := range []struct {
		total           int64
		claims, working int
		want            string
	}{
		{8 << 30, 0, 2, ""},
		{8 << 30, 1, 2, "assistant-tasks.admission_parallel"},
		{8 << 30, 3, 0, "assistant-tasks.admission_parallel"},
		{16 << 30, 3, 2, ""},
	} {
		sample.MemTotal = c.total
		f, _, why := New(now, m, sample)
		if why != nil {
			t.Fatal(why)
		}
		got := ""
		if denied := f.Check(2<<30, 20, 4, c.claims, c.working, true); denied != nil {
			got = denied.Key
		}
		if got != c.want {
			t.Fatalf("%+v: got %q", c, got)
		}
	}
}

func TestSmallMachineSwapGuardRespectsConfiguredMinMemory(t *testing.T) {
	now := time.Unix(100, 0)
	m := &proto.Machine{System: &proto.System{Cores: 4}}
	const total = int64(8 << 30)
	const halfGiB = int64(512 << 20)
	const twoGiB = int64(2 << 30)
	for _, c := range []struct {
		name      string
		available int64
		swap      int64
		minMemory int64
		claims    int
		want      string
	}{
		{
			name:      "lowered minMemory admits recovered 8 GiB machine under swap",
			available: 2250 << 20, // ~2.20 GiB
			swap:      2490 << 20, // ~2.43 GiB
			minMemory: halfGiB,
			want:      "",
		},
		{
			name:      "lowered minMemory still guards near OOM under heavy swap",
			available: 700 << 20, // below 0.75 GiB swap headroom
			swap:      2490 << 20,
			minMemory: halfGiB,
			want:      "assistant-tasks.admission_swap",
		},
		{
			name:      "lowered minMemory enforces direct memory floor without swap",
			available: 450 << 20,
			swap:      0,
			minMemory: halfGiB,
			want:      "assistant-tasks.admission_memory",
		},
		{
			name:      "in-flight claim expands swap headroom without false block",
			available: 2250 << 20,
			swap:      2490 << 20,
			minMemory: halfGiB,
			claims:    1, // effective min 1.0 GiB, swap headroom 1.5 GiB
			want:      "",
		},
		{
			name:      "in-flight claim blocks when available falls under swap headroom",
			available: 1400 << 20,
			swap:      2490 << 20,
			minMemory: halfGiB,
			claims:    1, // effective min 1.0 GiB, swap headroom 1.5 GiB
			want:      "assistant-tasks.admission_swap",
		},
		{
			name:      "default 2 GiB minMemory preserves 3 GiB swap recovery bar",
			available: (3 << 30) - 1,
			swap:      2 << 30,
			minMemory: twoGiB,
			want:      "assistant-tasks.admission_swap",
		},
		{
			name:      "high minMemory caps swap guard at 3/8 RAM and falls through to memory floor",
			available: 3500 << 20,
			swap:      3 << 30,
			minMemory: 4 << 30,
			want:      "assistant-tasks.admission_memory",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			sample := &proto.MetricSample{
				T:        now.Unix(),
				MemTotal: total,
				MemUsed:  total - c.available,
				SwapUsed: c.swap,
			}
			f, _, why := New(now, m, sample)
			if why != nil {
				t.Fatal(why)
			}
			got := ""
			if denied := f.Check(c.minMemory, 20, 4, c.claims, 1, true); denied != nil {
				got = denied.Key
			}
			if got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}
