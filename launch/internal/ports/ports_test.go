package ports

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestAllocate(t *testing.T) {
	// New names get the lowest free ports, in name order.
	got, err := Allocate([]string{"b", "a"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"a": 10000, "b": 10001}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	// Existing names keep their port; removed names free theirs; busy ports
	// are skipped; out-of-range and duplicate previous ports are reassigned.
	prev := map[string]int{"a": 10000, "gone": 10001, "c": 10005, "d": 80, "e": 10005}
	busy := func(p int) bool { return p == 10001 }
	got, err = Allocate([]string{"a", "c", "d", "e", "new"}, prev, busy)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"a": 10000, "c": 10005, "d": 10002, "e": 10003, "new": 10004}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestAllocateFull(t *testing.T) {
	_, err := Allocate([]string{"a"}, nil, func(int) bool { return true })
	if err == nil {
		t.Fatal("expected an error when every port is busy")
	}
}

// The loopback rule guards exactly launch's port range, and drift check 7
// looks for exactly the rule the file loads (D97).
func TestLoopbackRuleMatches(t *testing.T) {
	nft, err1 := os.ReadFile("../../../files/usr/share/gantry/loopback.nft")
	checks, err2 := os.ReadFile("../../../files/usr/libexec/gantry/checks.sh")
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	rule := fmt.Sprintf(`oifname "lo" tcp dport %d-%d meta skuid != { root, caddy } reject with tcp reset`, First, Last)
	if !strings.Contains(string(nft), "\t\t"+rule+"\n") {
		t.Errorf("loopback.nft doesn't have the rule for ports %d-%d:\n%s", First, Last, rule)
	}
	// nft prints users back by uid; checks.sh fills in Caddy's on the box.
	printed := fmt.Sprintf(`oifname \"lo\" tcp dport %d-%d meta skuid != { 0, $(id -u caddy 2>/dev/null) } reject with tcp reset`, First, Last)
	if !strings.Contains(string(checks), `rule="`+printed+`"`) {
		t.Errorf("checks.sh (drift check 7) doesn't look for the rule loopback.nft loads:\n%s", rule)
	}
}
