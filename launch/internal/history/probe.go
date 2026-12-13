package history

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Net is one reading of the default-route interface's byte counters.
type Net struct {
	Iface  string
	Boot   string // /proc/sys/kernel/random/boot_id
	Rx, Tx uint64
}

// ReadNet reads the counters of the interface carrying the default route
// (/proc/net/route), from /proc/net/dev under root.
func ReadNet(root string) (Net, error) {
	iface, err := defaultIface(filepath.Join(root, "proc/net/route"))
	if err != nil {
		return Net{}, err
	}
	n := Net{Iface: iface}
	if b, err := os.ReadFile(filepath.Join(root, "proc/sys/kernel/random/boot_id")); err == nil {
		n.Boot = strings.TrimSpace(string(b))
	}
	f, err := os.Open(filepath.Join(root, "proc/net/dev"))
	if err != nil {
		return Net{}, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok || strings.TrimSpace(name) != iface {
			continue
		}
		// Receive: bytes packets errs drop fifo frame compressed multicast;
		// then transmit: bytes ...
		fl := strings.Fields(rest)
		if len(fl) < 9 {
			return Net{}, fmt.Errorf("/proc/net/dev: short line for %s", iface)
		}
		n.Rx, _ = strconv.ParseUint(fl[0], 10, 64)
		n.Tx, _ = strconv.ParseUint(fl[8], 10, 64)
		return n, nil
	}
	return Net{}, fmt.Errorf("/proc/net/dev: no %s", iface)
}

// defaultIface is the interface of the IPv4 default route (destination
// 00000000) with the lowest metric.
func defaultIface(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	best, bestMetric := "", -1
	for _, line := range strings.Split(string(b), "\n")[1:] {
		f := strings.Fields(line)
		if len(f) < 7 || f[1] != "00000000" {
			continue
		}
		m, _ := strconv.Atoi(f[6])
		if bestMetric < 0 || m < bestMetric {
			best, bestMetric = f[0], m
		}
	}
	if best == "" {
		return "", fmt.Errorf("no default route in %s", path)
	}
	return best, nil
}

// IPChecker asks Cloudflare for the box's public IP and DNS for the ping
// name, hourly (D73). Cloudflare's trace page answers with the address the
// request came from (ip=...). The name is resolved through Cloudflare's
// DNS-over-HTTPS, not the box's resolver: a home router often answers the
// lab's names with the box's LAN address, which would make the check warn
// every hour while the public record is fine, and plain DNS could be
// forged on the way. The question is what the internet sees.
type IPChecker struct {
	TraceURL string
	Client   *http.Client
	// DoHURL is the DNS-over-HTTPS endpoint (Cloudflare's JSON API) the
	// name's A records are asked of; Lookup, when set, replaces it (tests).
	DoHURL string
	Lookup func(ctx context.Context, host string) ([]string, error)
	// Every is how often to check; a failed check is retried after Retry.
	Every, Retry time.Duration
}

func NewIPChecker() *IPChecker {
	return &IPChecker{
		TraceURL: "https://1.1.1.1/cdn-cgi/trace",
		Client:   &http.Client{Timeout: 5 * time.Second},
		DoHURL:   "https://1.1.1.1/dns-query",
		Every:    time.Hour,
		Retry:    10 * time.Minute,
	}
}

// lookup asks DoHURL for host's A records: one HTTPS GET, answered in
// JSON ({"Status":0,"Answer":[{"type":1,"data":"1.2.3.4"}, ...]}). The
// public IP from the trace is IPv4, so A records are what it's compared
// with; a CNAME in the chain is followed by the resolver.
func (c *IPChecker) lookup(ctx context.Context, host string) ([]string, error) {
	if c.Lookup != nil {
		return c.Lookup(ctx, host)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", c.DoHURL+"?"+url.Values{"name": {host}, "type": {"A"}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/dns-json")
	res, err := c.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("%s", res.Status)
	}
	var r struct {
		Status int
		Answer []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		}
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&r); err != nil {
		return nil, fmt.Errorf("reply: %w", err)
	}
	switch r.Status {
	case 0:
	case 3:
		return nil, fmt.Errorf("no such name")
	default:
		return nil, fmt.Errorf("DNS status %d", r.Status)
	}
	var addrs []string
	for _, a := range r.Answer {
		if a.Type == 1 && net.ParseIP(a.Data) != nil {
			addrs = append(addrs, a.Data)
		}
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("no A record")
	}
	return addrs, nil
}

// Due says whether the last check is old enough to check again.
func (c *IPChecker) Due(last IP, dnsName string, now time.Time) bool {
	wait := c.Every
	if last.Error != "" {
		wait = c.Retry
	}
	return last.DNSName != dnsName || now.Sub(time.Unix(last.Checked, 0)) >= wait
}

// Check looks up both. A failure of either is recorded in Error; the
// other half is still filled in.
func (c *IPChecker) Check(ctx context.Context, dnsName string, now time.Time) IP {
	ip := IP{Checked: now.Unix(), DNSName: dnsName}
	var errs []string
	if pub, err := c.public(ctx); err != nil {
		errs = append(errs, "public IP: "+err.Error())
	} else {
		ip.Public = pub
	}
	if dnsName != "" {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		addrs, err := c.lookup(ctx, dnsName)
		if err != nil {
			errs = append(errs, "DNS: "+err.Error())
		}
		sort.Strings(addrs)
		ip.DNS = addrs
	}
	ip.Error = strings.Join(errs, "; ")
	return ip
}

func (c *IPChecker) public(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", c.TraceURL, nil)
	if err != nil {
		return "", err
	}
	res, err := c.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", fmt.Errorf("%s", res.Status)
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "ip="); ok {
			if net.ParseIP(strings.TrimSpace(v)) == nil {
				return "", fmt.Errorf("not an address: %q", v)
			}
			return strings.TrimSpace(v), nil
		}
	}
	return "", fmt.Errorf("no ip= line in the reply")
}
