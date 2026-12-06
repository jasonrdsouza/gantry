package ports

import (
	"reflect"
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
