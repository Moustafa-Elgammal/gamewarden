package main

import "testing"

func TestStaffTurns(t *testing.T) {
	for conns, want := range map[int]int{1: 1, 3: 1, 4: 2, 8: 2, 11: 2, 12: 3, 40: 10} {
		if got := staffTurns(conns); got != want {
			t.Errorf("%d connections: %d turns, want %d", conns, got, want)
		}
	}
}
