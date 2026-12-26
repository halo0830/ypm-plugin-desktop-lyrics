// Package timeline turns the sparse playback snapshots the plugin receives
// into a position at any later moment, without polling the player per frame.
package timeline

// Anchor is a playback position seen at a wall-clock time. At is Unix
// milliseconds; Position is milliseconds into the track.
type Anchor struct {
	Position int64 `json:"positionMs"`
	At       int64 `json:"atMs"`
	Playing  bool  `json:"playing"`
	Duration int64 `json:"durationMs,omitempty"`
}

// PositionAt is where the track is at now (Unix milliseconds). While paused
// the position stays where the anchor left it; a duration, when known,
// caps the estimate.
func (a Anchor) PositionAt(now int64) int64 {
	pos := a.Position
	if a.Playing {
		if d := now - a.At; d > 0 {
			pos += d
		}
	}
	if pos < 0 {
		pos = 0
	}
	if a.Duration > 0 && pos > a.Duration {
		pos = a.Duration
	}
	return pos
}
