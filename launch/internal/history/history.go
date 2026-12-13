// Package history keeps the box's recent past for the status page (D73):
// one sample a minute for the last 24 hours (load, memory, network rates)
// and a line a day for the last 31 days (network totals, disk used), in
// one small JSON file under /var/lib/gantry. launch-status records a
// sample each minute; launch puts a ready-to-draw Summary into
// status.json, so the status page never reads this file.
//
// It's this machine's own record: kept across reboots and updates (bootc
// never touches /var), not backed up, and lost when the box is replaced.
package history

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"
)

// Path is the history file.
const Path = "/var/lib/gantry/history/history.json"

const (
	keepMinutes = 24 * time.Hour
	keepDays    = 31 // a whole month, for "this month"
	bucket      = 5 * time.Minute
	buckets     = int(keepMinutes / bucket) // 288
)

// Sample is one minute: the 1-minute load average, memory in use, and the
// average network rates since the previous sample, in bytes a second.
type Sample struct {
	T    int64   `json:"t"` // unix seconds
	Load float64 `json:"load"`
	Mem  uint64  `json:"mem"`
	Rx   float64 `json:"rx"`
	Tx   float64 `json:"tx"`
}

// Day is one local calendar day: bytes received and sent, and the disk in
// use at the day's last sample.
type Day struct {
	Date string `json:"date"` // 2006-01-02, host time zone
	Rx   uint64 `json:"rx"`
	Tx   uint64 `json:"tx"`
	Disk uint64 `json:"disk"`
}

// Counters is the last raw reading of the interface's byte counters, to
// take the next difference from. The kernel's counters restart at zero on
// every boot, hence the boot ID.
type Counters struct {
	T     int64  `json:"t"`
	Boot  string `json:"boot"`
	Iface string `json:"iface"`
	Rx    uint64 `json:"rx"`
	Tx    uint64 `json:"tx"`
}

// IP is the last public IP check (hourly): what the internet sees as the
// box's address, and what DNS says for the ping name.
type IP struct {
	Checked int64    `json:"checked"` // unix seconds
	Public  string   `json:"public,omitempty"`
	Error   string   `json:"error,omitempty"`
	DNSName string   `json:"dns_name,omitempty"`
	DNS     []string `json:"dns,omitempty"`
}

// File is the history file's content.
type File struct {
	Minutes []Sample  `json:"minutes"`
	Days    []Day     `json:"days"`
	Last    *Counters `json:"last,omitempty"`
	IP      IP        `json:"ip"`
}

// Reading is what the box measures each minute.
type Reading struct {
	Load     float64
	MemUsed  uint64
	DiskUsed uint64
	Net      Net
}

// Load reads the history file; a missing one is an empty history.
func Load(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &File{}, nil
	}
	if err != nil {
		return nil, err
	}
	var f File
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

// Lock takes the history's own lock (path + ".lock"), held from Load to
// Save so two writers can't lose each other's minute. launch-status is
// the only writer, and systemd never runs it twice at once; the lock
// covers a hand-run "launch status-refresh" too. Readers (a sync carrying
// the summary forward) don't need it: Save replaces the file in one step.
func Lock(path string) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

// Save replaces the history file atomically.
func Save(path string, f *File) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Record adds this minute's reading. Network bytes are the difference
// from the last reading: since boot when the box rebooted in between (the
// counters restarted at zero), none when the interface changed.
func (f *File) Record(now time.Time, r Reading) {
	var dRx, dTx uint64
	var rx, tx float64
	if l := f.Last; l != nil && r.Net.Iface != "" && l.Iface == r.Net.Iface {
		switch {
		case l.Boot != r.Net.Boot || r.Net.Rx < l.Rx || r.Net.Tx < l.Tx:
			dRx, dTx = r.Net.Rx, r.Net.Tx // counters restarted
		default:
			dRx, dTx = r.Net.Rx-l.Rx, r.Net.Tx-l.Tx
		}
		if dt := now.Unix() - l.T; dt > 0 {
			rx, tx = float64(dRx)/float64(dt), float64(dTx)/float64(dt)
		}
	}
	if r.Net.Iface != "" {
		f.Last = &Counters{T: now.Unix(), Boot: r.Net.Boot, Iface: r.Net.Iface, Rx: r.Net.Rx, Tx: r.Net.Tx}
	}

	// Rounded: whole bytes a second and load to two decimals are all the
	// page shows, and full float precision would double the file, which is
	// rewritten every minute.
	f.Minutes = append(f.Minutes, Sample{T: now.Unix(), Load: math.Round(r.Load*100) / 100, Mem: r.MemUsed,
		Rx: math.Round(rx), Tx: math.Round(tx)})
	cut := now.Add(-keepMinutes).Unix()
	i := sort.Search(len(f.Minutes), func(i int) bool { return f.Minutes[i].T > cut })
	f.Minutes = f.Minutes[i:]

	date := now.Local().Format("2006-01-02")
	if n := len(f.Days); n == 0 || f.Days[n-1].Date != date {
		f.Days = append(f.Days, Day{Date: date})
	}
	d := &f.Days[len(f.Days)-1]
	d.Rx += dRx
	d.Tx += dTx
	if r.DiskUsed > 0 {
		d.Disk = r.DiskUsed
	}
	if len(f.Days) > keepDays {
		f.Days = f.Days[len(f.Days)-keepDays:]
	}
}

// Bucket is five minutes of samples, reduced to each measure's peak so a
// short burst still shows. N is how many samples it holds; 0 is a gap
// (the box was off, or launch-status didn't run).
type Bucket struct {
	T    int64   `json:"t"` // start, unix seconds
	N    int     `json:"n"`
	Load float64 `json:"load"`
	Mem  uint64  `json:"mem"`
	Rx   float64 `json:"rx"`
	Tx   float64 `json:"tx"`
}

// Totals is bytes received and sent.
type Totals struct {
	Rx uint64 `json:"rx"`
	Tx uint64 `json:"tx"`
}

// Summary is what status.json carries for the status page: the last 24
// hours as 288 five-minute buckets (oldest first), the last 30 days, the
// current rates, totals and the IP check.
type Summary struct {
	Iface   string   `json:"iface,omitempty"`
	RxRate  float64  `json:"rx_rate"`
	TxRate  float64  `json:"tx_rate"`
	Buckets []Bucket `json:"buckets"`
	Days    []Day    `json:"days"`
	Today   Totals   `json:"today"`
	Month   Totals   `json:"month"`
	IP      IP       `json:"ip"`
}

// Summary reduces the history for the page, as of now.
func (f *File) Summary(now time.Time) *Summary {
	s := &Summary{IP: f.IP, Buckets: make([]Bucket, buckets)}
	if f.Last != nil {
		s.Iface = f.Last.Iface
	}
	end := now.Truncate(bucket).Add(bucket) // the current bucket ends here
	start := end.Add(-keepMinutes)
	for i := range s.Buckets {
		s.Buckets[i].T = start.Add(time.Duration(i) * bucket).Unix()
	}
	for _, m := range f.Minutes {
		i := int((m.T - start.Unix()) / int64(bucket.Seconds()))
		if i < 0 || i >= buckets {
			continue
		}
		b := &s.Buckets[i]
		b.N++
		b.Load = max(b.Load, m.Load)
		b.Mem = max(b.Mem, m.Mem)
		b.Rx = max(b.Rx, m.Rx)
		b.Tx = max(b.Tx, m.Tx)
	}
	if n := len(f.Minutes); n > 0 && now.Unix()-f.Minutes[n-1].T < 3*60 {
		s.RxRate, s.TxRate = f.Minutes[n-1].Rx, f.Minutes[n-1].Tx
	}
	today, month := now.Local().Format("2006-01-02"), now.Local().Format("2006-01")
	for _, d := range f.Days {
		if d.Date == today {
			s.Today = Totals{d.Rx, d.Tx}
		}
		if d.Date[:7] == month {
			s.Month.Rx += d.Rx
			s.Month.Tx += d.Tx
		}
	}
	s.Days = f.Days[max(0, len(f.Days)-30):]
	return s
}
