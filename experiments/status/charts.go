package main

// History graphs and the Network card (D73). launch summarises its history
// file into status.json: 288 five-minute buckets for the last 24 hours
// (each measure's peak) and a line a day for 30 days. This draws them as
// inline SVG on the server, so the page stays free of scripts: hovering a
// graph shows the hour's figures through SVG <title>s.

import (
	"fmt"
	"html"
	"html/template"
	"math"
	"slices"
	"strings"
	"time"
)

type History struct {
	Iface   string   `json:"iface"`
	RxRate  float64  `json:"rx_rate"` // bytes a second
	TxRate  float64  `json:"tx_rate"`
	Buckets []Bucket `json:"buckets"`
	Days    []Day    `json:"days"`
	Today   Totals   `json:"today"`
	Month   Totals   `json:"month"`
	IP      IPCheck  `json:"ip"`
}

type Bucket struct {
	T    int64   `json:"t"`
	N    int     `json:"n"` // samples; 0 is a gap
	Load float64 `json:"load"`
	Mem  uint64  `json:"mem"`
	Rx   float64 `json:"rx"`
	Tx   float64 `json:"tx"`
}

type Day struct {
	Date string `json:"date"`
	Rx   uint64 `json:"rx"`
	Tx   uint64 `json:"tx"`
	Disk uint64 `json:"disk"`
}

type Totals struct {
	Rx uint64 `json:"rx"`
	Tx uint64 `json:"tx"`
}

type IPCheck struct {
	Checked int64    `json:"checked"`
	Public  string   `json:"public"`
	Error   string   `json:"error"`
	DNSName string   `json:"dns_name"`
	DNS     []string `json:"dns"`
}

// NetView is the Network card.
type NetView struct {
	Iface       string
	In, Out     string // current rates, or "" when unknown
	Chart       template.HTML
	Axis        []string
	Days        template.HTML
	Today       [2]string // in, out
	Month       [2]string
	PublicIP    string
	DNSName     string
	DNS         string
	Match       bool   // the public IP is among the DNS answers
	IPProblem   string // a mismatch, for the callout
	IPChecked   bool
	IPError     string
	HaveTraffic bool
}

// Graph geometry, in SVG user units; the SVGs stretch to the card's width.
const (
	gw     = 288.0 // one unit per five-minute bucket
	sparkH = 40.0
	diskH  = 34.0
	netH   = 112.0
	daysW  = 300.0
	daysH  = 84.0
)

// histories attaches a graph to each host meter and builds the Network
// card. A status without history (an older launch) shows neither.
func (v *View) histories(st Status) {
	h := st.History
	if h == nil || len(h.Buckets) == 0 {
		return
	}
	for i := range v.Meters {
		m := &v.Meters[i]
		switch m.Label {
		case "Load":
			if st.Host.CPUs > 0 {
				vals, ok := series(h.Buckets, func(b Bucket) float64 { return b.Load / float64(st.Host.CPUs) * 100 })
				m.Chart, m.Caption = spark(h.Buckets, vals, ok, 100, "Load per CPU", func(x float64) string { return fmt.Sprintf("%.0f%%", x) })
			}
		case "Memory":
			if st.Host.MemTotal > 0 {
				vals, ok := series(h.Buckets, func(b Bucket) float64 { return float64(b.Mem) })
				m.Chart, m.Caption = spark(h.Buckets, vals, ok, float64(st.Host.MemTotal), "Memory used", func(x float64) string { return humanBytes(uint64(x)) })
			}
		case "Disk":
			m.Chart, m.Caption = diskTrend(h.Days, st.Host.DiskTotal)
		}
	}
	v.Net = netView(h)
	if v.Net.IPProblem != "" {
		v.add(Warn, "network", "%s", v.Net.IPProblem)
	}
}

func series(bs []Bucket, f func(Bucket) float64) ([]float64, []bool) {
	vals, ok := make([]float64, len(bs)), make([]bool, len(bs))
	for i, b := range bs {
		if b.N > 0 {
			vals[i], ok[i] = f(b), true
		}
	}
	return vals, ok
}

// clock is a bucket's local start time.
func clock(t int64) string { return time.Unix(t, 0).Local().Format("15:04") }

// hourTitles are the hover zones: one per hour (12 buckets), each with a
// title made by label from the hour's buckets.
func hourTitles(bs []Bucket, w, h float64, label func(lo, hi int) string) string {
	var b strings.Builder
	n := len(bs)
	for lo := 0; lo < n; lo += 12 {
		hi := min(lo+12, n)
		end := bs[hi-1].T + 300
		fmt.Fprintf(&b, `<rect x="%.1f" y="0" width="%.1f" height="%.0f" fill="transparent"><title>%s–%s · %s</title></rect>`,
			float64(lo)*w/float64(n), float64(hi-lo)*w/float64(n), h, clock(bs[lo].T), clock(end), html.EscapeString(label(lo, hi)))
	}
	return b.String()
}

// runs splits the points into runs of consecutive buckets with data, so a
// gap (the box was off) breaks the line instead of being drawn across.
func runs(ok []bool) [][2]int {
	var out [][2]int
	for i := 0; i < len(ok); {
		if !ok[i] {
			i++
			continue
		}
		j := i
		for j < len(ok) && ok[j] {
			j++
		}
		out = append(out, [2]int{i, j})
		i = j
	}
	return out
}

// spark is a 24-hour line in neutral ink with a faint wash, its current
// value marked, and a caption naming the peak and when it was.
func spark(bs []Bucket, vals []float64, ok []bool, vmax float64, label string, f func(float64) string) (template.HTML, string) {
	n := len(vals)
	peak := -1
	for i := range vals {
		if ok[i] && (peak < 0 || vals[i] > vals[peak]) {
			peak = i
		}
	}
	if peak < 0 {
		return "", "collecting"
	}
	vmax = max(vmax, vals[peak])
	x := func(i int) float64 { return (float64(i) + 0.5) * gw / float64(n) }
	y := func(v float64) float64 { return sparkH - 2 - v/vmax*(sparkH-6) }
	var shapes strings.Builder
	for _, r := range runs(ok) {
		var pts strings.Builder
		for i := r[0]; i < r[1]; i++ {
			fmt.Fprintf(&pts, "%.1f,%.1f ", x(i), y(vals[i]))
		}
		p := strings.TrimSpace(pts.String())
		fmt.Fprintf(&shapes, `<polygon class="wash" points="%.1f,%.0f %s %.1f,%.0f"/><polyline class="ln" points="%s"/>`,
			x(r[0]), sparkH, p, x(r[1]-1), sparkH, p)
	}
	titles := hourTitles(bs, gw, sparkH, func(lo, hi int) string {
		best := -1
		for i := lo; i < hi; i++ {
			if ok[i] && (best < 0 || vals[i] > vals[best]) {
				best = i
			}
		}
		if best < 0 {
			return "no data"
		}
		return "peak " + f(vals[best])
	})
	dot := ""
	if ok[n-1] {
		dot = fmt.Sprintf(`<span class="now-dot" style="top:%.1f%%"></span>`, y(vals[n-1])/sparkH*100)
	}
	svg := fmt.Sprintf(`<div class="hist"><svg viewBox="0 0 %.0f %.0f" preserveAspectRatio="none" role="img" aria-label="%s, last 24 hours">%s%s</svg>%s</div>`,
		gw, sparkH, label, shapes.String(), titles, dot)
	return template.HTML(svg), fmt.Sprintf("peak %s at %s", f(vals[peak]), clock(bs[peak].T))
}

// diskTrend is the disk in use at the end of each of the last 30 days,
// with the growth per week: whether it's creeping towards full.
func diskTrend(days []Day, total uint64) (template.HTML, string) {
	var ds []Day
	for _, d := range days {
		if d.Disk > 0 {
			ds = append(ds, d)
		}
	}
	if len(ds) < 2 {
		return "", "collecting"
	}
	lo, hi := float64(ds[0].Disk), float64(total)
	for _, d := range ds {
		lo = min(lo, float64(d.Disk))
		hi = max(hi, float64(d.Disk))
	}
	lo *= 0.98
	n := len(ds)
	x := func(i int) float64 { return float64(i) * gw / float64(n-1) }
	y := func(v uint64) float64 { return diskH - 2 - (float64(v)-lo)/(hi-lo)*(diskH-6) }
	var pts, hits strings.Builder
	for i, d := range ds {
		fmt.Fprintf(&pts, "%.1f,%.1f ", x(i), y(d.Disk))
		fmt.Fprintf(&hits, `<rect x="%.1f" y="0" width="%.1f" height="%.0f" fill="transparent"><title>%s · %s</title></rect>`,
			float64(i)*gw/float64(n), gw/float64(n), diskH, d.Date, humanBytes(d.Disk))
	}
	p := strings.TrimSpace(pts.String())
	svg := fmt.Sprintf(`<div class="hist"><svg viewBox="0 0 %.0f %.0f" preserveAspectRatio="none" role="img" aria-label="Disk used, last %d days">`+
		`<polygon class="wash" points="0,%.0f %s %.0f,%.0f"/><polyline class="ln" points="%s"/>%s</svg>`+
		`<span class="now-dot" style="top:%.1f%%"></span></div>`,
		gw, diskH, n, diskH, p, gw, diskH, p, hits.String(), y(ds[n-1].Disk)/diskH*100)
	first, last := ds[0], ds[n-1]
	t0, _ := time.Parse("2006-01-02", first.Date)
	t1, _ := time.Parse("2006-01-02", last.Date)
	span := max(t1.Sub(t0).Hours()/24, 1)
	week := (float64(last.Disk) - float64(first.Disk)) / span * 7
	sign := "+"
	if week < 0 {
		sign, week = "−", -week
	}
	return template.HTML(svg), fmt.Sprintf("%s → %s · %s%s a week", humanBytes(first.Disk), humanBytes(last.Disk), sign, humanBytes(uint64(week)))
}

// bits formats a rate in bytes a second as bits, the way links are sold.
func bits(bps float64) string {
	b := bps * 8
	switch {
	case b >= 1e9:
		return fmt.Sprintf("%.1f Gbit/s", b/1e9)
	case b >= 1e6:
		return fmt.Sprintf("%.1f Mbit/s", b/1e6)
	case b >= 1e3:
		return fmt.Sprintf("%.0f kbit/s", b/1e3)
	default:
		return fmt.Sprintf("%.0f bit/s", b)
	}
}

// logScale maps a rate onto 0..1 from 10 kbit/s to 1 Gbit/s, so a quiet
// hour and a 200 Mbit/s update both stay readable.
func logScale(bps float64) float64 {
	b := bps * 8
	if b <= 0 {
		return 0
	}
	return max(0, min(1, (math.Log10(b)-4)/5))
}

func netView(h *History) *NetView {
	nv := &NetView{Iface: h.Iface, DNSName: h.IP.DNSName}
	rx, okRx := series(h.Buckets, func(b Bucket) float64 { return b.Rx })
	tx, _ := series(h.Buckets, func(b Bucket) float64 { return b.Tx })
	for i := range okRx {
		if okRx[i] && (rx[i] > 0 || tx[i] > 0) {
			nv.HaveTraffic = true
		}
	}
	if h.Iface != "" && (h.RxRate > 0 || h.TxRate > 0) {
		nv.In, nv.Out = bits(h.RxRate), bits(h.TxRate)
	}
	nv.Chart = mirrored(h.Buckets, rx, tx, okRx)
	nv.Axis = axis(h.Buckets)
	nv.Days = dailyBars(h.Days)
	nv.Today = [2]string{humanBytes(h.Today.Rx) + " in", humanBytes(h.Today.Tx) + " out"}
	nv.Month = [2]string{humanBytes(h.Month.Rx) + " in", humanBytes(h.Month.Tx) + " out"}

	ip := h.IP
	nv.IPChecked, nv.IPError, nv.PublicIP = ip.Checked > 0, ip.Error, ip.Public
	nv.DNS = strings.Join(ip.DNS, ", ")
	nv.Match = ip.Public != "" && slices.Contains(ip.DNS, ip.Public)
	if ip.Public != "" && len(ip.DNS) > 0 && !nv.Match {
		nv.IPProblem = fmt.Sprintf("DNS doesn't point at this box: %s is %s, but the box's public IP is %s",
			ip.DNSName, nv.DNS, ip.Public)
	}
	return nv
}

// axis labels the 24-hour graphs: the times a quarter of the way along,
// then now.
func axis(bs []Bucket) []string {
	n := len(bs)
	return []string{clock(bs[0].T), clock(bs[n/4].T), clock(bs[n/2].T), clock(bs[3*n/4].T), "now"}
}

// mirrored is the 24-hour traffic graph: in above the axis, out below.
func mirrored(bs []Bucket, rx, tx []float64, ok []bool) template.HTML {
	n := len(bs)
	mid := netH / 2
	x := func(i int) float64 { return (float64(i) + 0.5) * gw / float64(n) }
	var shapes strings.Builder
	for _, r := range runs(ok) {
		for _, side := range []struct {
			class string
			vals  []float64
			dir   float64
		}{{"in", rx, -1}, {"out", tx, 1}} {
			fmt.Fprintf(&shapes, `<polygon class="%s" points="%.1f,%.0f`, side.class, x(r[0]), mid)
			for i := r[0]; i < r[1]; i++ {
				fmt.Fprintf(&shapes, " %.1f,%.1f", x(i), mid+side.dir*logScale(side.vals[i])*(mid-4))
			}
			fmt.Fprintf(&shapes, ` %.1f,%.0f"/>`, x(r[1]-1), mid)
		}
	}
	var grid strings.Builder
	for _, s := range []float64{0.4, 0.8} { // 1 Mbit/s and 100 Mbit/s
		for _, dir := range []float64{-1, 1} {
			yy := mid + dir*s*(mid-4)
			fmt.Fprintf(&grid, `<line class="grid" x1="0" x2="%.0f" y1="%.1f" y2="%.1f"/>`, gw, yy, yy)
		}
	}
	titles := hourTitles(bs, gw, netH, func(lo, hi int) string {
		var pi, po float64
		any := false
		for i := lo; i < hi; i++ {
			if ok[i] {
				any = true
				pi, po = max(pi, rx[i]), max(po, tx[i])
			}
		}
		if !any {
			return "no data"
		}
		return fmt.Sprintf("in peak %s · out peak %s", bits(pi), bits(po))
	})
	return template.HTML(fmt.Sprintf(`<svg viewBox="0 0 %.0f %.0f" preserveAspectRatio="none" role="img" aria-label="Network traffic, last 24 hours">%s%s<line class="axis-line" x1="0" x2="%.0f" y1="%.0f" y2="%.0f"/>%s</svg>`,
		gw, netH, grid.String(), shapes.String(), gw, mid, mid, titles))
}

// dailyBars is traffic per day, in above the axis and out below, with
// rounded ends and a gap between bars.
func dailyBars(days []Day) template.HTML {
	if len(days) == 0 {
		return ""
	}
	n := 30
	bw := daysW / float64(n)
	mid := daysH / 2
	var mx uint64 = 1
	for _, d := range days {
		mx = max(mx, d.Rx, d.Tx)
	}
	var b strings.Builder
	off := n - len(days) // right-align: today is last
	for i, d := range days {
		x, w := float64(off+i)*bw+1, bw-2
		hIn := max(float64(d.Rx)/float64(mx)*(mid-3), 2)
		hOut := max(float64(d.Tx)/float64(mx)*(mid-3), 2)
		fmt.Fprintf(&b, `<g><title>%s · in %s · out %s</title>`, d.Date, humanBytes(d.Rx), humanBytes(d.Tx))
		fmt.Fprintf(&b, `<path class="in" d="M%.1f,%.1f v%.1f q0,-2 2,-2 h%.1f q2,0 2,2 v%.1f z"/>`, x, mid-1, -(hIn - 2), w-4, hIn-2)
		fmt.Fprintf(&b, `<path class="out" d="M%.1f,%.1f v%.1f q0,2 2,2 h%.1f q2,0 2,-2 v%.1f z"/></g>`, x, mid+1, hOut-2, w-4, -(hOut - 2))
	}
	return template.HTML(fmt.Sprintf(`<svg class="days" viewBox="0 0 %.0f %.0f" role="img" aria-label="Network traffic per day, last 30 days">%s<line class="axis-line" x1="0" x2="%.0f" y1="%.0f" y2="%.0f"/></svg>`,
		daysW, daysH, b.String(), daysW, mid, mid))
}
