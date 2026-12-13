package history

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mkNet(boot, iface string, rx, tx uint64) Net {
	return Net{Iface: iface, Boot: boot, Rx: rx, Tx: tx}
}

func TestRecordRatesAndTotals(t *testing.T) {
	time.Local = time.UTC
	f := &File{}
	t0 := time.Date(2026, 12, 12, 23, 58, 0, 0, time.UTC)
	f.Record(t0, Reading{Load: 0.5, MemUsed: 100, DiskUsed: 1000, Net: mkNet("b1", "ens4", 1_000, 500)})
	if s := f.Minutes[0]; s.Rx != 0 || s.Tx != 0 {
		t.Errorf("first sample has no previous reading, so no rate: %+v", s)
	}
	f.Record(t0.Add(time.Minute), Reading{Load: 0.7, MemUsed: 120, DiskUsed: 1010, Net: mkNet("b1", "ens4", 61_000, 6_500)})
	if s := f.Minutes[1]; s.Rx != 1000 || s.Tx != 100 {
		t.Errorf("rates over 60 s: %+v", s)
	}
	// Reboot: the counters restart at zero, so the new values are all new bytes.
	f.Record(t0.Add(3*time.Minute), Reading{Net: mkNet("b2", "ens4", 12_000, 1_200)})
	if s := f.Minutes[2]; s.Rx != 100 || s.Tx != 10 {
		t.Errorf("after a reboot, bytes since boot over 120 s: %+v", s)
	}
	// Interface changed: no difference to take.
	f.Record(t0.Add(4*time.Minute), Reading{Net: mkNet("b2", "eth0", 99_999, 99_999)})
	if s := f.Minutes[3]; s.Rx != 0 {
		t.Errorf("interface change must not count: %+v", s)
	}
	if len(f.Days) != 2 || f.Days[0].Date != "2026-12-12" || f.Days[0].Rx != 60_000 || f.Days[0].Disk != 1010 {
		t.Errorf("days: %+v", f.Days)
	}
	if f.Days[1].Date != "2026-12-13" || f.Days[1].Rx != 12_000 || f.Days[1].Tx != 1_200 {
		t.Errorf("the reboot's bytes land on the new day: %+v", f.Days[1])
	}
}

func TestRecordNoNetwork(t *testing.T) {
	f := &File{}
	now := time.Unix(1_800_000_000, 0)
	f.Record(now, Reading{Net: mkNet("b1", "ens4", 1000, 1000)})
	f.Record(now.Add(time.Minute), Reading{Load: 1}) // no default route this minute
	f.Record(now.Add(2*time.Minute), Reading{Net: mkNet("b1", "ens4", 13_000, 1000)})
	if f.Minutes[1].Rx != 0 || f.Minutes[2].Rx != 100 {
		t.Errorf("the gap's bytes count once, over the whole gap: %+v", f.Minutes)
	}
}

func TestRetention(t *testing.T) {
	f := &File{}
	start := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	for d := 0; d < 40; d++ {
		f.Record(start.AddDate(0, 0, d), Reading{})
	}
	if len(f.Days) != keepDays || f.Days[0].Date != "2026-10-10" {
		t.Errorf("keeps %d days from %s, want %d from 2026-10-10", len(f.Days), f.Days[0].Date, keepDays)
	}
	f = &File{}
	for m := 0; m < 26*60; m++ {
		f.Record(start.Add(time.Duration(m)*time.Minute), Reading{})
	}
	if len(f.Minutes) != 24*60 {
		t.Errorf("keeps %d minutes, want 1440", len(f.Minutes))
	}
}

func TestSummary(t *testing.T) {
	time.Local = time.UTC
	f := &File{}
	now := time.Date(2026, 12, 12, 15, 2, 0, 0, time.UTC)
	f.Days = []Day{{Date: "2026-11-30", Rx: 7}, {Date: "2026-12-01", Rx: 5, Tx: 1}}
	base := now.Add(-10 * time.Minute)
	for i, rx := range []uint64{0, 60, 6000, 6060, 6120} { // a burst in the second minute
		f.Record(base.Add(time.Duration(i)*time.Minute), Reading{Load: float64(i), MemUsed: uint64(i * 10), Net: mkNet("b", "ens4", rx, 0)})
	}
	s := f.Summary(now)
	if len(s.Buckets) != 288 {
		t.Fatalf("%d buckets", len(s.Buckets))
	}
	last := s.Buckets[287]
	if time.Unix(last.T, 0).UTC() != time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC) {
		t.Errorf("the last bucket is the current five minutes: %v", time.Unix(last.T, 0).UTC())
	}
	var withData []Bucket
	for _, b := range s.Buckets {
		if b.N > 0 {
			withData = append(withData, b)
		}
	}
	// Samples at 14:52..14:56: buckets 14:50 (3 samples) and 14:55 (2).
	if len(withData) != 2 || withData[0].N != 3 || withData[1].N != 2 {
		t.Fatalf("buckets with data: %+v", withData)
	}
	if withData[0].Rx != 99 || withData[0].Load != 2 || withData[0].Mem != 20 {
		t.Errorf("a bucket keeps each measure's peak: %+v", withData[0])
	}
	if s.RxRate != 0 {
		t.Errorf("the last sample is 6 minutes old, so there's no current rate: %v", s.RxRate)
	}
	if s.Today.Rx != 6120 || s.Month.Rx != 5+6120 || s.Month.Tx != 1 {
		t.Errorf("today %+v month %+v", s.Today, s.Month)
	}
}

func TestSaveLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history", "history.json")
	f, err := Load(path)
	if err != nil || len(f.Minutes) != 0 {
		t.Fatalf("a missing file is an empty history: %v %+v", err, f)
	}
	f.Record(time.Unix(1_800_000_000, 0), Reading{Load: 1.5, Net: mkNet("b", "ens4", 1, 2)})
	if err := Save(path, f); err != nil {
		t.Fatal(err)
	}
	g, err := Load(path)
	if err != nil || len(g.Minutes) != 1 || g.Minutes[0].Load != 1.5 || g.Last.Tx != 2 {
		t.Errorf("round trip: %v %+v", err, g)
	}
}

func TestReadNet(t *testing.T) {
	root := t.TempDir()
	write := func(p, s string) {
		os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o755)
		os.WriteFile(filepath.Join(root, p), []byte(s), 0o644)
	}
	write("proc/net/route", "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n"+
		"podman0\t0000580A\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0\n"+
		"wlan0\t00000000\t0101A8C0\t0003\t0\t0\t600\t00000000\t0\t0\t0\n"+
		"ens4\t00000000\t0100960A\t0003\t0\t0\t100\t00000000\t0\t0\t0\n")
	write("proc/net/dev", "Inter-|   Receive                                                |  Transmit\n"+
		" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n"+
		"    lo: 9999 10 0 0 0 0 0 0 9999 10 0 0 0 0 0 0\n"+
		"  ens4: 123456789 1000 0 0 0 0 0 0 98765 900 0 0 0 0 0 0\n")
	write("proc/sys/kernel/random/boot_id", "abc-123\n")
	n, err := ReadNet(root)
	if err != nil || n != (Net{Iface: "ens4", Boot: "abc-123", Rx: 123456789, Tx: 98765}) {
		t.Errorf("lowest-metric default route's counters: %+v %v", n, err)
	}
	write("proc/net/route", "Iface\tDestination\n")
	if _, err := ReadNet(root); err == nil || !strings.Contains(err.Error(), "no default route") {
		t.Errorf("no default route: %v", err)
	}
}

func TestIPChecker(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("fl=12f\nh=1.1.1.1\nip=136.90.46.16\nts=1765\nvisit_scheme=https\n"))
	}))
	defer srv.Close()
	c := NewIPChecker()
	c.TraceURL = srv.URL
	c.Lookup = func(ctx context.Context, host string) ([]string, error) {
		if host != "ping.lab.dsouza.io" {
			t.Errorf("looked up %q", host)
		}
		return []string{"136.90.46.16"}, nil
	}
	now := time.Unix(1_800_000_000, 0)
	ip := c.Check(context.Background(), "ping.lab.dsouza.io", now)
	if ip.Public != "136.90.46.16" || len(ip.DNS) != 1 || ip.Error != "" || ip.Checked != now.Unix() {
		t.Errorf("%+v", ip)
	}
	if c.Due(ip, "ping.lab.dsouza.io", now.Add(59*time.Minute)) || !c.Due(ip, "ping.lab.dsouza.io", now.Add(time.Hour)) {
		t.Error("checks hourly")
	}
	if !c.Due(ip, "ping.other.example", now.Add(time.Minute)) {
		t.Error("a new ping name checks at once")
	}
	c.Lookup = func(ctx context.Context, host string) ([]string, error) { return nil, errors.New("no such host") }
	c.TraceURL = srv.URL + "/missing"
	srv.Config.Handler = http.NotFoundHandler()
	ip = c.Check(context.Background(), "ping.lab.dsouza.io", now)
	if ip.Public != "" || !strings.Contains(ip.Error, "public IP: 404") || !strings.Contains(ip.Error, "DNS: no such host") {
		t.Errorf("both failures recorded: %+v", ip)
	}
	if c.Due(ip, "ping.lab.dsouza.io", now.Add(9*time.Minute)) || !c.Due(ip, "ping.lab.dsouza.io", now.Add(10*time.Minute)) {
		t.Error("a failed check retries after 10 minutes")
	}
}

func TestSamplesAreRounded(t *testing.T) {
	f := &File{}
	now := time.Unix(1_800_000_000, 0)
	f.Record(now, Reading{Net: mkNet("b", "ens4", 0, 0)})
	f.Record(now.Add(time.Minute), Reading{Load: 0.4166666, Net: mkNet("b", "ens4", 61_421, 100)})
	if s := f.Minutes[1]; s.Load != 0.42 || s.Rx != 1024 || s.Tx != 2 {
		t.Errorf("rounded sample: %+v", s)
	}
}

// TestFileSize keeps the full file small (about 103 KB; 154 KB unrounded):
// 1440 minutes and 31 days at
// realistic values, rewritten every minute.
func TestFileSize(t *testing.T) {
	f := &File{}
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	var rx, tx uint64
	for m := 0; m < 31*24*60; m += 60 { // a sample an hour fills the 31 days
		f.Record(start.Add(time.Duration(m)*time.Minute), Reading{DiskUsed: 44_454_166_528})
	}
	end := start.Add(31 * 24 * time.Hour)
	for m := 0; m < 24*60; m++ {
		rx += 1_234_567 + uint64(m*7919)
		tx += 345_678 + uint64(m*104729)
		f.Record(end.Add(time.Duration(m)*time.Minute), Reading{Load: 0.4166666 + float64(m%7)/3, MemUsed: 2_867_123_456,
			DiskUsed: 44_454_166_528, Net: mkNet("b", "ens4", rx, tx)})
	}
	path := filepath.Join(t.TempDir(), "h.json")
	if err := Save(path, f); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(path)
	if len(f.Minutes) != 1440 || len(f.Days) != 31 || st.Size() > 110_000 {
		t.Errorf("%d minutes, %d days, %d bytes; want 1440, 31, at most 110 KB", len(f.Minutes), len(f.Days), st.Size())
	}
	t.Logf("full history file: %d bytes", st.Size())
}

// TestDoHLookup: the name's A records come from the DoH endpoint's JSON,
// CNAMEs skipped; NXDOMAIN and an empty answer are errors.
func TestDoHLookup(t *testing.T) {
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Query().Get("name") + " " + r.URL.Query().Get("type") + " " + r.Header.Get("Accept")
		switch r.URL.Query().Get("name") {
		case "ping.lab.dsouza.io":
			w.Write([]byte(`{"Status":0,"Answer":[{"name":"ping.lab.dsouza.io","type":5,"data":"home.ddns.example."},{"name":"home.ddns.example","type":1,"data":"73.219.40.12"}]}`))
		case "gone.example":
			w.Write([]byte(`{"Status":3}`))
		default:
			w.Write([]byte(`{"Status":0}`))
		}
	}))
	defer srv.Close()
	c := NewIPChecker()
	c.DoHURL = srv.URL
	addrs, err := c.lookup(context.Background(), "ping.lab.dsouza.io")
	if err != nil || len(addrs) != 1 || addrs[0] != "73.219.40.12" || asked != "ping.lab.dsouza.io A application/dns-json" {
		t.Errorf("addrs %v err %v asked %q", addrs, err, asked)
	}
	if _, err := c.lookup(context.Background(), "gone.example"); err == nil || err.Error() != "no such name" {
		t.Errorf("NXDOMAIN: %v", err)
	}
	if _, err := c.lookup(context.Background(), "empty.example"); err == nil || err.Error() != "no A record" {
		t.Errorf("no answer: %v", err)
	}
}
