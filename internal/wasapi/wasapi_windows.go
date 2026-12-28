//go:build windows

package wasapi

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"ypm-plugin-desktop-lyrics/internal/spectrum"
)

// GUID is the in-memory layout of a Windows GUID.
type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	clsidMMDeviceEnumerator = guid{0xbcde0395, 0xe52f, 0x467c, [8]byte{0x8e, 0x3d, 0xc4, 0x57, 0x92, 0x91, 0x69, 0x2e}}
	iidIMMDeviceEnumerator  = guid{0xa95664d2, 0x9614, 0x4f35, [8]byte{0xa7, 0x46, 0xde, 0x8d, 0xb6, 0x36, 0x17, 0xe6}}
	iidIAudioClient         = guid{0x1cb9ad4c, 0xdbfa, 0x4c32, [8]byte{0xb1, 0x78, 0xc2, 0xf5, 0x68, 0xa7, 0x03, 0xb2}}
	iidIAudioCaptureClient  = guid{0xc8adbd64, 0xe71e, 0x48a0, [8]byte{0xa4, 0xde, 0x18, 0x5c, 0x39, 0x5c, 0xd3, 0x17}}
)

var (
	ole32                = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree    = ole32.NewProc("CoTaskMemFree")
)

type hresult int32

func (e hresult) Error() string { return fmt.Sprintf("wasapi: HRESULT 0x%08X", uint32(e)) }

// ptrFromUintptr turns an address the platform handed us (COM out parameters,
// interface vtables) back into a pointer. Keeping it in one place also keeps
// go vet's unsafeptr check quiet without disabling cgo or the check.
func ptrFromUintptr(u uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&u))
}

func comMethod(obj uintptr, index int) uintptr {
	vtbl := *(*uintptr)(ptrFromUintptr(obj))
	return *(*uintptr)(ptrFromUintptr(vtbl + uintptr(index)*unsafe.Sizeof(uintptr(0))))
}

func comCall(obj uintptr, index int, args ...uintptr) (uintptr, error) {
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, obj)
	all = append(all, args...)
	r1, _, _ := syscall.SyscallN(comMethod(obj, index), all...)
	if int32(r1) < 0 {
		return r1, hresult(int32(r1))
	}
	return r1, nil
}

func comRelease(obj uintptr) {
	if obj != 0 {
		_, _ = comCall(obj, 2)
	}
}

// Capture is one loopback capture session. Bands returns the latest smoothed
// spectrum; Done closes when the capture stops (on Stop or on error).
type Capture struct {
	latest spectrum.Latest
	stop   chan struct{}
	done   chan struct{}
	once   sync.Once
	mu     sync.Mutex
	err    error
}

// Start opens loopback capture of the default playback device. It returns
// once the device is running, or with the initialization error.
func Start() (*Capture, error) {
	c := &Capture{stop: make(chan struct{}), done: make(chan struct{})}
	ready := make(chan error, 1)
	go c.loop(ready)
	if err := <-ready; err != nil {
		<-c.done
		return nil, err
	}
	return c, nil
}

func (c *Capture) setErr(err error) {
	c.mu.Lock()
	if c.err == nil {
		c.err = err
	}
	c.mu.Unlock()
}

// Err is the error that ended the capture, if any.
func (c *Capture) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Bands returns a copy of the current bar heights.
func (c *Capture) Bands() []float32 { return c.latest.Load() }

// BandsInto copies the current bar heights into dst without allocating.
func (c *Capture) BandsInto(dst []float32) { c.latest.LoadInto(dst) }

// Done closes when the capture loop has exited.
func (c *Capture) Done() <-chan struct{} { return c.done }

// Stop ends the capture and waits for its COM resources to be released.
func (c *Capture) Stop() {
	c.once.Do(func() { close(c.stop) })
	<-c.done
}

func (c *Capture) loop(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(c.done)
	if err := coInitialize(); err != nil {
		ready <- err
		return
	}
	defer procCoUninitialize.Call()

	var enumerator, device, client, captureClient uintptr
	cleanup := func() {
		comRelease(captureClient)
		if client != 0 {
			_, _ = comCall(client, 11) // Stop
			comRelease(client)
		}
		comRelease(device)
		comRelease(enumerator)
	}
	fail := func(err error) {
		c.setErr(err)
		cleanup()
		ready <- err
	}
	// 1. Device enumerator.
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)), 0, 23,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)), uintptr(unsafe.Pointer(&enumerator)))
	if int32(hr) < 0 {
		fail(fmt.Errorf("CoCreateInstance(MMDeviceEnumerator): %w", hresult(int32(hr))))
		return
	}
	// 2. Default render endpoint (eRender=0, eConsole=0).
	if _, err := comCall(enumerator, 4, 0, 0, uintptr(unsafe.Pointer(&device))); err != nil {
		fail(fmt.Errorf("GetDefaultAudioEndpoint: %w", err))
		return
	}
	comRelease(enumerator)
	enumerator = 0
	// 3. Audio client on the endpoint.
	if _, err := comCall(device, 3, uintptr(unsafe.Pointer(&iidIAudioClient)), 23, 0, uintptr(unsafe.Pointer(&client))); err != nil {
		fail(fmt.Errorf("Activate(IAudioClient): %w", err))
		return
	}
	// 4. Mix format.
	var fmtPtr uintptr
	if _, err := comCall(client, 8, uintptr(unsafe.Pointer(&fmtPtr))); err != nil {
		fail(fmt.Errorf("GetMixFormat: %w", err))
		return
	}
	if fmtPtr == 0 {
		fail(errors.New("wasapi: no mix format"))
		return
	}
	cb := *(*uint16)(ptrFromUintptr(fmtPtr + 16))
	raw := unsafe.Slice((*byte)(ptrFromUintptr(fmtPtr)), 18+int(cb))
	format, err := ParseFormat(raw)
	if err != nil {
		procCoTaskMemFree.Call(fmtPtr)
		fail(fmt.Errorf("ParseFormat: %w", err))
		return
	}
	// 5. Shared-mode loopback client; 100 ms buffer, timer driven.
	_, err = comCall(client, 3, 0, uintptr(audioClientLoopback), 1000000, 0, fmtPtr, 0)
	procCoTaskMemFree.Call(fmtPtr)
	if err != nil {
		fail(fmt.Errorf("Initialize(loopback): %w", err))
		return
	}
	if _, err := comCall(client, 14, uintptr(unsafe.Pointer(&iidIAudioCaptureClient)), uintptr(unsafe.Pointer(&captureClient))); err != nil {
		fail(fmt.Errorf("GetService(IAudioCaptureClient): %w", err))
		return
	}
	if _, err := comCall(client, 10); err != nil { // Start
		fail(fmt.Errorf("IAudioClient.Start: %w", err))
		return
	}
	// The capture is running; from here on cleanup runs in the defer below.
	ready <- nil
	defer cleanup()
	defer c.latest.Clear()

	analyzer := spectrum.NewAnalyzer(format.SampleRate)
	// The overlay samples the spectrum at 10–20 fps, so analyzing at 20 Hz
	// avoids FFT work nobody displays. Smoothing uses the real elapsed time.
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	var scratch []float32
	lastAnalyze := time.Now()
	for {
		select {
		case <-c.stop:
			return
		default:
		}
		gotSamples, err := pump(captureClient, format, analyzer, &scratch)
		if err != nil {
			c.setErr(err)
			return
		}
		now := time.Now()
		if gotSamples || analyzer.HasSignal() {
			dt := now.Sub(lastAnalyze)
			lastAnalyze = now
			if dt < 2*time.Millisecond {
				dt = 2 * time.Millisecond
			}
			if dt > 100*time.Millisecond {
				dt = 100 * time.Millisecond
			}
			c.latest.Store(analyzer.AnalyzeAfter(dt))
		}
		select {
		case <-c.stop:
			return
		case <-ticker.C:
		}
	}
}

func coInitialize() error {
	r, _, _ := procCoInitializeEx.Call(0, 0) // COINIT_MULTITHREADED
	if int32(r) < 0 {
		return hresult(int32(r))
	}
	return nil
}

// pump drains all packets currently queued in the capture client. It reuses
// scratch for decoding and reports whether it saw any non-silent audio frames;
// silent packets still advance the analyzer's ring so a paused/silent passage
// can decay, but a fully silent passage does no FFT once it has decayed.
func pump(captureClient uintptr, f Format, analyzer *spectrum.Analyzer, scratch *[]float32) (bool, error) {
	got := false
	for {
		var packet uint32
		if _, err := comCall(captureClient, 5, uintptr(unsafe.Pointer(&packet))); err != nil {
			return got, err
		}
		if packet == 0 {
			return got, nil
		}
		var data uintptr
		var frames, flags uint32
		var devPos, qpcPos uint64
		if _, err := comCall(captureClient, 3,
			uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&frames)), uintptr(unsafe.Pointer(&flags)),
			uintptr(unsafe.Pointer(&devPos)), uintptr(unsafe.Pointer(&qpcPos))); err != nil {
			return got, err
		}
		if frames > 0 {
			if flags&bufferSilent != 0 || data == 0 {
				analyzer.PushSilence(int(frames))
			} else {
				got = true
				raw := unsafe.Slice((*byte)(ptrFromUintptr(data)), int(frames)*f.BlockAlign)
				*scratch = DecodeToMonoInto((*scratch)[:0], raw, f)
				analyzer.Push(*scratch)
			}
		}
		if _, err := comCall(captureClient, 4, uintptr(frames)); err != nil {
			return got, err
		}
	}
}
