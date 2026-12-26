package timeline

import "testing"

func TestPositionWhilePlaying(t *testing.T) {
	a := Anchor{Position: 1000, At: 5000, Playing: true, Duration: 3000}
	if got := a.PositionAt(5000); got != 1000 {
		t.Fatalf("same moment: %d", got)
	}
	if got := a.PositionAt(6500); got != 2500 {
		t.Fatalf("later: %d", got)
	}
	if got := a.PositionAt(99999); got != 3000 {
		t.Fatalf("capped: %d", got)
	}
	if got := a.PositionAt(4000); got != 1000 {
		t.Fatalf("clock skew: %d", got)
	}
}

func TestPositionWhilePaused(t *testing.T) {
	a := Anchor{Position: 1200, At: 5000, Playing: false, Duration: 3000}
	if got := a.PositionAt(90000); got != 1200 {
		t.Fatalf("paused: %d", got)
	}
}
