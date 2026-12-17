package api

import (
	"fmt"
	"reflect"
	"runtime"
	"sync"
	"testing"
)

// Source-derived tests for audio_bridge.go (CALL-001). These are pure tests:
// no malgo device, no Wails runtime, no network.

func TestMuteFrame(t *testing.T) {
	tests := []struct {
		name     string
		frame    []float32
		muted    bool
		want     []float32
		wantSame bool // unmuted path must return the input slice itself
	}{
		{
			name:     "not muted returns same samples unchanged",
			frame:    []float32{0.1, -0.2, 0.3},
			muted:    false,
			want:     []float32{0.1, -0.2, 0.3},
			wantSame: true,
		},
		{
			name:  "muted returns all zeros of equal length",
			frame: []float32{0.1, -0.2, 0.3},
			muted: true,
			want:  []float32{0, 0, 0},
		},
		{
			name:  "muted empty slice",
			frame: []float32{},
			muted: true,
			want:  []float32{},
		},
		{
			name:  "muted nil slice",
			frame: nil,
			muted: true,
			want:  nil,
		},
		{
			name:  "input is not mutated when muted",
			frame: []float32{0.25, -0.75, 1.5},
			muted: true,
			want:  []float32{0, 0, 0},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Work on a private copy so any mutation of the caller's slice is
			// visible in `input` and can be asserted below.
			input := append([]float32(nil), tt.frame...)
			original := append([]float32(nil), tt.frame...)

			got := muteFrame(input, tt.muted)

			if len(got) != len(tt.want) {
				t.Fatalf("muteFrame() length = %d, want %d", len(got), len(tt.want))
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("muteFrame()[%d] = %v, want %v", i, got[i], tt.want[i])
				}
			}

			// The input must never be modified, in either mode.
			if !reflect.DeepEqual(input, original) {
				t.Errorf("muteFrame mutated its input: got %v, want %v", input, original)
			}

			// Unmuted reuses the input; muted must allocate a distinct slice.
			if len(input) > 0 && len(got) > 0 {
				sameBacking := &got[0] == &input[0]
				if tt.wantSame && !sameBacking {
					t.Error("muteFrame(unmuted) did not return the input slice")
				}
				if tt.muted && sameBacking {
					t.Error("muteFrame(muted) reused the input slice instead of allocating a fresh one")
				}
			}
		})
	}
}

func TestLiveAudioBridgeSetMuted(t *testing.T) {
	t.Parallel()

	// Zero value only: no hardware device is opened by SetMuted/IsMuted.
	var b LiveAudioBridge

	if b.IsMuted() {
		t.Fatal("zero-value bridge IsMuted() = true, want false")
	}
	b.SetMuted(true)
	if !b.IsMuted() {
		t.Fatal("IsMuted() = false after SetMuted(true)")
	}
	b.SetMuted(true) // idempotent
	if !b.IsMuted() {
		t.Fatal("IsMuted() = false after a repeated SetMuted(true)")
	}
	b.SetMuted(false)
	if b.IsMuted() {
		t.Fatal("IsMuted() = true after SetMuted(false)")
	}
}

// ---------------------------------------------------------
// Playback jitter ring (D-AUDIOJIT-001)
// ---------------------------------------------------------

func TestNewPCMRingRoundsToPowerOfTwo(t *testing.T) {
	tests := []struct {
		name string
		n    int
		want int
	}{
		{name: "one", n: 1, want: 1},
		{name: "already power of two", n: 2048, want: 2048},
		{name: "rounds up", n: 100, want: 128},
		{name: "one past power of two", n: 2049, want: 4096},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newPCMRing(tt.n)
			if len(r.buf) != tt.want {
				t.Fatalf("newPCMRing(%d) capacity = %d, want %d", tt.n, len(r.buf), tt.want)
			}
			if int(r.mask) != tt.want-1 {
				t.Fatalf("newPCMRing(%d) mask = %d, want %d", tt.n, r.mask, tt.want-1)
			}
		})
	}
}

func TestPCMRingOrdering(t *testing.T) {
	tests := []struct {
		name   string
		writes [][]float32
		reads  []int
		want   [][]float32
	}{
		{
			name:   "single frame round trip",
			writes: [][]float32{{1, 2, 3, 4}},
			reads:  []int{4},
			want:   [][]float32{{1, 2, 3, 4}},
		},
		{
			name:   "frames keep their order across reads",
			writes: [][]float32{{1, 2}, {3, 4}, {5, 6}},
			reads:  []int{2, 4},
			want:   [][]float32{{1, 2}, {3, 4, 5, 6}},
		},
		{
			name:   "partial reads split a frame",
			writes: [][]float32{{1, 2, 3, 4}},
			reads:  []int{1, 2, 5},
			want:   [][]float32{{1}, {2, 3}, {4}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newPCMRing(8)
			for _, w := range tt.writes {
				r.write(w)
			}
			for i, size := range tt.reads {
				dst := make([]float32, size)
				n := r.read(dst)
				if !reflect.DeepEqual(dst[:n], tt.want[i]) {
					t.Fatalf("read %d = %v (n=%d), want %v", i, dst[:n], n, tt.want[i])
				}
			}
		})
	}
}

func TestPCMRingWrapAround(t *testing.T) {
	r := newPCMRing(4) // mask 3: indices wrap several times
	dst := make([]float32, 1)
	for i := 0; i < 10; i++ {
		v := float32(i + 1)
		r.write([]float32{v})
		if n := r.read(dst); n != 1 || dst[0] != v {
			t.Fatalf("iteration %d: read = %v (n=%d), want [%v]", i, dst[:n], n, v)
		}
	}
}

func TestPCMRingOverflowDropsNewest(t *testing.T) {
	r := newPCMRing(4) // capacity 4
	r.write([]float32{1, 2, 3})

	// Only one slot free: a two-sample frame is dropped whole, never
	// truncated and never overwriting unread audio.
	r.write([]float32{4, 5})
	if got := r.used(r.in.Load(), r.out.Load()); got != 3 {
		t.Fatalf("after oversized write, queued = %d, want 3", got)
	}

	r.write([]float32{4}) // exact fit
	r.write([]float32{5}) // full: dropped
	if got := r.used(r.in.Load(), r.out.Load()); got != 4 {
		t.Fatalf("after filling ring, queued = %d, want 4", got)
	}

	dst := make([]float32, 8)
	n := r.read(dst)
	if want := []float32{1, 2, 3, 4}; !reflect.DeepEqual(dst[:n], want) {
		t.Fatalf("drained = %v, want %v", dst[:n], want)
	}
}

func TestPCMRingUnderflow(t *testing.T) {
	r := newPCMRing(4)
	dst := make([]float32, 4)

	if n := r.read(dst); n != 0 {
		t.Fatalf("read on empty ring = %d, want 0", n)
	}
	r.write([]float32{9})
	if n := r.read(dst); n != 1 || dst[0] != 9 {
		t.Fatalf("read after one write = %v (n=%d), want [9]", dst[:n], n)
	}
	if n := r.read(dst); n != 0 {
		t.Fatalf("read after drain = %d, want 0", n)
	}
}

func TestDrainPlayback(t *testing.T) {
	tests := []struct {
		name           string
		queued         []float32
		frames         int
		actualChannels int
		want           []float32
	}{
		{
			name:           "mono passes through and pads underflow with silence",
			queued:         []float32{1, 2},
			frames:         4,
			actualChannels: 1,
			want:           []float32{1, 2, 0, 0},
		},
		{
			name:           "mono is upmixed to every channel",
			queued:         []float32{5, 6},
			frames:         3,
			actualChannels: 2,
			want:           []float32{5, 5, 6, 6, 0, 0},
		},
		{
			name:           "empty ring yields silence",
			frames:         2,
			actualChannels: 1,
			want:           []float32{0, 0},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &LiveAudioBridge{playback: newPCMRing(16)}
			if len(tt.queued) > 0 {
				b.playback.write(tt.queued)
			}
			out := make([]float32, tt.frames*tt.actualChannels)
			b.drainPlayback(out, tt.frames, tt.actualChannels)
			if !reflect.DeepEqual(out, tt.want) {
				t.Fatalf("drainPlayback() = %v, want %v", out, tt.want)
			}
		})
	}
}

func TestDrainPlaybackAcrossChunks(t *testing.T) {
	b := &LiveAudioBridge{playback: newPCMRing(1024)}
	queued := make([]float32, 600)
	for i := range queued {
		queued[i] = float32(i + 1)
	}
	b.playback.write(queued)

	out := make([]float32, 700)
	b.drainPlayback(out, 700, 1)
	for i := 0; i < 600; i++ {
		if out[i] != float32(i+1) {
			t.Fatalf("out[%d] = %v, want %v", i, out[i], float32(i+1))
		}
	}
	for i := 600; i < 700; i++ {
		if out[i] != 0 {
			t.Fatalf("out[%d] = %v, want silence", i, out[i])
		}
	}
}

func TestWriteFrameAfterClose(t *testing.T) {
	b := &LiveAudioBridge{playback: newPCMRing(8)}
	b.isClosed.Store(true)

	if err := b.WriteFrame([]float32{1, 2, 3}); err == nil {
		t.Fatal("WriteFrame() after close = nil error, want error")
	}
	if n := b.playback.read(make([]float32, 8)); n != 0 {
		t.Fatalf("WriteFrame after close queued %d samples, want 0", n)
	}
}

func TestPCMRingConcurrentProducerConsumer(t *testing.T) {
	t.Parallel()

	const (
		frameLen = 8
		frames   = 5000
	)
	r := newPCMRing(64)

	var wg sync.WaitGroup
	wg.Add(2)
	done := make(chan struct{})

	// Producer: strictly increasing sample values, whole frames, dropping
	// when the ring is full (exactly like WriteFrame).
	go func() {
		defer wg.Done()
		defer close(done)
		next := float32(0)
		frame := make([]float32, frameLen)
		for f := 0; f < frames; f++ {
			for i := range frame {
				next++
				frame[i] = next
			}
			r.write(frame)
		}
	}()

	// Consumer: values must stay strictly increasing. Gaps are allowed
	// (overflow drops), reordering or duplication is not.
	go func() {
		defer wg.Done()
		var (
			last float32
			got  int
		)
		buf := make([]float32, frameLen)
		for {
			n := r.read(buf)
			for i := 0; i < n; i++ {
				if buf[i] <= last {
					t.Errorf("out of order: read %v after %v", buf[i], last)
					return
				}
				last = buf[i]
				got++
			}
			if n > 0 {
				continue
			}
			select {
			case <-done:
				// The producer closes done only after its last write, so an
				// empty ring now means everything is consumed.
				if got == 0 {
					t.Error("consumer saw no samples")
				}
				return
			default:
				runtime.Gosched()
			}
		}
	}()

	wg.Wait()
}

// ---------------------------------------------------------
// Lock-free microphone capture ring (D-AUDIOCAP-001)
// ---------------------------------------------------------

// newTestCaptureBridge builds a bridge with only the capture side wired:
// no malgo device, no Wails runtime, no network.
func newTestCaptureBridge() *LiveAudioBridge {
	return &LiveAudioBridge{
		capture:       newPCMRing(captureRingSamples),
		captureNotify: make(chan struct{}, 1),
		done:          make(chan struct{}),
	}
}

func TestDeviceFrames(t *testing.T) {
	tests := []struct {
		name       string
		floatCount int
		framecount uint32
		wantFrames int
		wantCh     int
	}{
		{name: "zero framecount is rejected instead of dividing by zero", floatCount: 960, framecount: 0, wantFrames: 0, wantCh: 0},
		{name: "zero samples is rejected", floatCount: 0, framecount: 0, wantFrames: 0, wantCh: 0},
		{name: "zero samples with a frame count", floatCount: 0, framecount: 480, wantFrames: 0, wantCh: 0},
		{name: "mono", floatCount: 480, framecount: 480, wantFrames: 480, wantCh: 1},
		{name: "stereo", floatCount: 960, framecount: 480, wantFrames: 480, wantCh: 2},
		{name: "more frames than samples clamps to the buffer", floatCount: 100, framecount: 480, wantFrames: 100, wantCh: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			frames, ch := deviceFrames(tt.floatCount, tt.framecount)
			if frames != tt.wantFrames || ch != tt.wantCh {
				t.Fatalf("deviceFrames(%d, %d) = (%d, %d), want (%d, %d)",
					tt.floatCount, tt.framecount, frames, ch, tt.wantFrames, tt.wantCh)
			}
		})
	}
}

func TestWriteCaptureDownmix(t *testing.T) {
	for _, ch := range []int{1, 2, 4} {
		t.Run(fmt.Sprintf("%d channel(s)", ch), func(t *testing.T) {
			b := newTestCaptureBridge()
			// Every channel of frame i carries the same value i+0.5, so the
			// downmix average is exactly i+0.5 whatever the channel count.
			raw := make([]float32, frameSamples*ch)
			for i := 0; i < frameSamples; i++ {
				for c := 0; c < ch; c++ {
					raw[i*ch+c] = float32(i) + 0.5
				}
			}
			b.writeCapture(raw, frameSamples, ch)

			got, err := b.ReadFrame()
			if err != nil {
				t.Fatalf("ReadFrame() error = %v", err)
			}
			if len(got) != frameSamples {
				t.Fatalf("ReadFrame() length = %d, want %d", len(got), frameSamples)
			}
			for i := range got {
				if want := float32(i) + 0.5; got[i] != want {
					t.Fatalf("frame[%d] = %v, want %v", i, got[i], want)
				}
			}
		})
	}
}

func TestWriteCaptureCoalescesWakeups(t *testing.T) {
	b := newTestCaptureBridge()
	b.writeCapture([]float32{1}, 1, 1)
	b.writeCapture([]float32{2}, 1, 1)

	if got := len(b.captureNotify); got != 1 {
		t.Fatalf("pending wake-ups = %d, want 1 (coalesced)", got)
	}
	if got := b.capture.queued(); got != 2 {
		t.Fatalf("queued samples = %d, want 2", got)
	}
}

func TestWriteCaptureDoesNotAllocate(t *testing.T) {
	b := newTestCaptureBridge()
	raw := make([]float32, frameSamples*2)

	allocs := testing.AllocsPerRun(100, func() {
		b.writeCapture(raw, frameSamples, 2)
	})
	if allocs != 0 {
		t.Fatalf("writeCapture allocated %v times per call, want 0", allocs)
	}
}

func TestReadFrameTrimsBacklog(t *testing.T) {
	b := newTestCaptureBridge()
	// Fifteen frames of a ramp: above the ten-frame backlog bound, below the
	// ring capacity.
	total := frameSamples * 15
	ramp := make([]float32, total)
	for i := range ramp {
		ramp[i] = float32(i)
	}
	b.writeCapture(ramp, total, 1)

	got, err := b.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame() error = %v", err)
	}
	wantOffset := total - captureBacklogSamples
	for i := range got {
		if want := ramp[wantOffset+i]; got[i] != want {
			t.Fatalf("frame[%d] = %v, want %v (stale samples were not skipped)", i, got[i], want)
		}
	}
}

func TestReadFrameMuted(t *testing.T) {
	b := newTestCaptureBridge()
	in := make([]float32, frameSamples)
	for i := range in {
		in[i] = 1
	}
	b.writeCapture(in, frameSamples, 1)
	b.SetMuted(true)

	got, err := b.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame() error = %v", err)
	}
	for i, v := range got {
		if v != 0 {
			t.Fatalf("muted frame[%d] = %v, want 0", i, v)
		}
	}
}

func TestReadFrameAfterClose(t *testing.T) {
	b := newTestCaptureBridge()
	b.isClosed.Store(true)

	if _, err := b.ReadFrame(); err == nil {
		t.Fatal("ReadFrame() after close = nil error, want error")
	}
}

func TestReadFrameComfortNoiseOnWake(t *testing.T) {
	b := newTestCaptureBridge()
	// Close marks the bridge closed and then closes done; closing done alone
	// deterministically exercises the wake-up select in waitForCapture.
	close(b.done)

	frame, err := b.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame() error = %v", err)
	}
	if len(frame) != frameSamples {
		t.Fatalf("ReadFrame() length = %d, want %d", len(frame), frameSamples)
	}
	var nonzero bool
	for _, v := range frame {
		if v != 0 {
			nonzero = true
			break
		}
	}
	if !nonzero {
		t.Fatal("comfort-noise frame is silent")
	}
}

func TestWaitForCapture(t *testing.T) {
	t.Run("returns true when enough samples are queued", func(t *testing.T) {
		b := newTestCaptureBridge()
		b.capture.write(make([]float32, frameSamples))
		if !b.waitForCapture(frameSamples) {
			t.Fatal("waitForCapture() = false with a full frame queued")
		}
	})
	t.Run("returns false when closed", func(t *testing.T) {
		b := newTestCaptureBridge()
		b.isClosed.Store(true)
		if b.waitForCapture(frameSamples) {
			t.Fatal("waitForCapture() = true on a closed bridge")
		}
	})
	t.Run("done channel wakes the waiter", func(t *testing.T) {
		b := newTestCaptureBridge()
		close(b.done)
		if b.waitForCapture(frameSamples) {
			t.Fatal("waitForCapture() = true after done was closed")
		}
	})
}

func TestPCMRingSkip(t *testing.T) {
	r := newPCMRing(8)
	r.write([]float32{1, 2, 3, 4})

	if n := r.skip(2); n != 2 {
		t.Fatalf("skip(2) = %d, want 2", n)
	}
	dst := make([]float32, 4)
	n := r.read(dst)
	if want := []float32{3, 4}; !reflect.DeepEqual(dst[:n], want) {
		t.Fatalf("read after skip = %v, want %v", dst[:n], want)
	}
	if n := r.skip(10); n != 0 {
		t.Fatalf("skip on an empty ring = %d, want 0", n)
	}
}
