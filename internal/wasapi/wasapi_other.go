//go:build !windows

package wasapi

// Capture is unavailable outside Windows.
type Capture struct{}

// Start reports ErrUnsupported on non-Windows systems.
func Start() (*Capture, error) { return nil, ErrUnsupported }

// Err is always ErrUnsupported.
func (c *Capture) Err() error { return ErrUnsupported }

// Bands returns nil.
func (c *Capture) Bands() []float32 { return nil }

// Done is closed immediately.
func (c *Capture) Done() <-chan struct{} { ch := make(chan struct{}); close(ch); return ch }

// Stop does nothing.
func (c *Capture) Stop() {}
