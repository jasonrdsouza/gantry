// Package ports assigns each experiment a loopback port (D45).
//
// The range sits between the ports common tools default to (3000, 5432,
// 8080, ...) and Linux's ephemeral range (32768 and up, used as source
// ports for outgoing connections), and above 1024 because experiments drop
// every capability, including CAP_NET_BIND_SERVICE.
package ports

import (
	"fmt"
	"sort"
)

const (
	First = 10000
	Last  = 10999
)

// Allocate gives every name a port. Names in prev keep their port when it's
// still in range and not taken; the rest get the lowest free port, in name
// order, so the result is deterministic. busy reports ports already bound
// by something else on the box (nil means none).
//
// The result is recorded in /var/cache/launch, like everything derived:
// if the cache is lost, ports may be reassigned, which is harmless because
// routes and units are rendered from the same result in the same step.
func Allocate(names []string, prev map[string]int, busy func(int) bool) (map[string]int, error) {
	if busy == nil {
		busy = func(int) bool { return false }
	}
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)

	out := map[string]int{}
	taken := map[int]bool{}
	for _, n := range sorted {
		if p, ok := prev[n]; ok && p >= First && p <= Last && !taken[p] {
			out[n], taken[p] = p, true
		}
	}
	next := First
	for _, n := range sorted {
		if _, ok := out[n]; ok {
			continue
		}
		for next <= Last && (taken[next] || busy(next)) {
			next++
		}
		if next > Last {
			return nil, fmt.Errorf("no free port in %d-%d for %s", First, Last, n)
		}
		out[n], taken[next] = next, true
	}
	return out, nil
}
