package main

import (
	"math"
	"strings"
	"testing"
)

func TestHistories(t *testing.T) {
	st := load(t, "testdata/ok.json")
	v := view(st, nil, sampleNow)
	var labels []string
	for _, m := range v.Meters {
		labels = append(labels, m.Label)
		if m.Chart == "" || m.Caption == "" {
			t.Errorf("%s has no history graph: %q", m.Label, m.Caption)
		}
	}
	if strings.Join(labels, ",") != "Load,Memory,Disk" {
		t.Errorf("meter order %v, want load, memory, disk", labels)
	}
	if c := v.Meters[2].Caption; !strings.Contains(c, "→") || !strings.Contains(c, "a week") {
		t.Errorf("disk caption %q", c)
	}
	if c := v.Meters[1].Caption; !strings.HasPrefix(c, "peak ") || !strings.Contains(c, " at ") {
		t.Errorf("memory caption %q", c)
	}
	n := v.Net
	if n == nil || !n.HaveTraffic || n.In == "" || n.Iface != "ens4" || !n.Match || n.IPProblem != "" || len(n.Axis) != 5 {
		t.Fatalf("network: %+v", n)
	}
	if v.Level != OK {
		t.Errorf("a matching DNS record is no problem: %+v", v.Problems)
	}
	if !strings.Contains(string(n.Chart), `class="in"`) || !strings.Contains(string(n.Chart), "<title>") || strings.Count(string(n.Days), "<g>") != 30 {
		t.Errorf("chart or day bars missing")
	}
}

func TestHistoryGapsAndMismatch(t *testing.T) {
	st := load(t, "testdata/status.json") // a reboot gap, and DNS pointing elsewhere
	v := view(st, nil, sampleNow)
	load := v.Meters[0]
	// The gap splits the line into two runs instead of drawing across it.
	if got := strings.Count(string(load.Chart), "<polyline"); got != 2 {
		t.Errorf("load line in %d pieces, want 2 around the gap", got)
	}
	if !strings.Contains(string(load.Chart), "no data") {
		t.Error("an hour inside the gap should say so on hover")
	}
	if v.Net.IPProblem == "" || v.Net.Match {
		t.Errorf("mismatch not reported: %+v", v.Net)
	}
	found := false
	for _, p := range v.Problems {
		found = found || (p.Anchor == "network" && p.Level == Warn && strings.Contains(p.Text, "73.219.40.12"))
	}
	if !found {
		t.Errorf("the mismatch is a warning under the verdict: %+v", v.Problems)
	}
}

func TestNoHistory(t *testing.T) {
	st := load(t, "testdata/ok.json")
	st.History = nil // an older launch
	v := view(st, nil, sampleNow)
	if v.Net != nil || v.Meters[0].Chart != "" {
		t.Error("without history there are no graphs and no Network card")
	}
}

func TestBitsAndScale(t *testing.T) {
	for bps, want := range map[float64]string{15: "120 bit/s", 125: "1 kbit/s", 125_000: "1.0 Mbit/s", 25_000_000: "200.0 Mbit/s", 250_000_000: "2.0 Gbit/s"} {
		if got := bits(bps); got != want {
			t.Errorf("bits(%v) = %q, want %q", bps, got, want)
		}
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	if !near(logScale(125_000), 0.4) || !near(logScale(12_500_000), 0.8) || logScale(0) != 0 || logScale(1e12) != 1 {
		t.Error("log scale: 1 Mbit/s at 0.4, 100 Mbit/s at 0.8, clamped to 0..1")
	}
}
