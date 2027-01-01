package sysinfo

import (
	"testing"
	"time"
)

func TestParseNvidiaSMI(t *testing.T) {
	raw := "0, NVIDIA H100 80GB HBM3, 81559, 80120\n1, NVIDIA GeForce RTX 4090, 24564, 21000\nbadrow\n"
	got := parseNvidiaSMI(raw)
	if len(got) != 2 {
		t.Fatalf("got %d gpus, want 2", len(got))
	}
	if got[0].Index != 0 || got[0].Name != "NVIDIA H100 80GB HBM3" || got[0].MemMB != 81559 || got[0].FreeMB != 80120 || got[0].Backend != "cuda" {
		t.Fatalf("gpu[0] = %+v", got[0])
	}
	if got[1].Index != 1 || got[1].MemMB != 24564 || got[1].FreeMB != 21000 {
		t.Fatalf("gpu[1] = %+v", got[1])
	}
}

func TestProbeGPUsCached(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	calls := 0
	p := &Probe{
		Now: func() time.Time { return now },
		DetectGPUs: func() []GPUInfo {
			calls++
			return []GPUInfo{{Index: 0, Name: "RTX 5090", MemMB: 32768, FreeMB: 30000, Backend: "cuda"}}
		},
	}
	g1 := p.GPUs()
	g2 := p.GPUs()
	if calls != 1 || len(g1) != 1 || len(g2) != 1 || g2[0].Name != "RTX 5090" {
		t.Fatalf("calls=%d g1=%+v g2=%+v", calls, g1, g2)
	}
	now = now.Add(61 * time.Second)
	_ = p.GPUs()
	if calls != 2 {
		t.Fatalf("expected refresh after 60s, calls=%d", calls)
	}
}
