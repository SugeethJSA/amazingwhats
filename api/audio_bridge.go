package api

import (
	"fmt"
	"log"
	"math"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/gen2brain/malgo"
)

const (
	sampleRate   = 16000
	channels     = 1
	frameSamples = 960 // 60ms at 16kHz — matches meowcaller's FrameSamples constant
)

type LiveAudioBridge struct {
	malgoCtx *malgo.AllocatedContext
	device   *malgo.Device

	// capture is a lock-free SPSC ring of microphone PCM: the malgo realtime
	// callback is its only producer and ReadFrame its only consumer. It
	// replaces the mutex-guarded append buffer so the audio thread never
	// waits on ReadFrame and never allocates. (D-AUDIOCAP-001)
	capture *pcmRing
	// captureNotify is a one-slot wake-up from the realtime callback to
	// ReadFrame. The callback only ever attempts a non-blocking send, so a
	// full slot (or a reader that is not waiting) can never block it.
	captureNotify chan struct{}
	// done is closed by Close to wake a ReadFrame parked on captureNotify.
	done chan struct{}
	// readMu serializes ReadFrame callers. It is consumer-side only: the
	// realtime callback never touches it.
	readMu sync.Mutex

	// playback is a lock-free SPSC ring of speaker PCM. WriteFrame is the
	// only producer; the malgo realtime callback is the only consumer. There
	// is deliberately no mutex: the audio thread must never wait on a lock
	// held by non-realtime code. (D-AUDIOJIT-001)
	playback *pcmRing

	// isClosed is read by ReadFrame, WriteFrame and the audio callback, and
	// written by Close. An atomic.Bool avoids the data race that existed when
	// Close mutated it under the old capture mutex while WriteFrame read it
	// under playbackMu. (D-AUD-004f)
	isClosed atomic.Bool
	phase    float64 // for synthetic comfort noise

	// muted is the LOCAL microphone mute flag. meowcaller has no public local
	// mute setter (its OnMuteState callback only reports the REMOTE party), so
	// we zero frames in our own AudioSource instead. Guarded by an atomic.Bool
	// because MuteCall/Wails and the meowcaller reader run on different
	// goroutines. (CALL-001)
	muted atomic.Bool

	logCounter int
}

// NewLiveAudioBridge initializes a duplex malgo hardware device at 16kHz Mono.
func NewLiveAudioBridge() (*LiveAudioBridge, error) {
	bridge := &LiveAudioBridge{
		capture:       newPCMRing(captureRingSamples),
		captureNotify: make(chan struct{}, 1),
		done:          make(chan struct{}),
		playback:      newPCMRing(playbackRingSamples),
	}

	// Initialize Malgo Context
	malgoCtx, err := malgo.InitContext(nil, malgo.ContextConfig{}, func(msg string) {
		// Uncomment for deep audio debugging: log.Printf("[malgo] %v", msg)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to init malgo context: %w", err)
	}
	bridge.malgoCtx = malgoCtx

	deviceConfig := malgo.DefaultDeviceConfig(malgo.Duplex)
	deviceConfig.Capture.Format = malgo.FormatF32
	deviceConfig.Capture.Channels = channels
	deviceConfig.Playback.Format = malgo.FormatF32
	deviceConfig.Playback.Channels = channels
	deviceConfig.SampleRate = sampleRate

	onRecvFrames := func(pOutputSample, pInputSamples []byte, framecount uint32) {
		// --- CAPTURE (Mic -> capture ring) ---
		// framecount == 0 would divide by zero when deriving the channel
		// count, so both halves of the callback bail out explicitly.
		// (D-AUDIOCAP-001)
		if pInputSamples != nil && framecount > 0 {
			floatCount := len(pInputSamples) / 4
			if frames, actualChannels := deviceFrames(floatCount, framecount); frames > 0 {
				rawSamples := unsafe.Slice((*float32)(unsafe.Pointer(&pInputSamples[0])), floatCount)
				bridge.writeCapture(rawSamples, frames, actualChannels)
			}
		}

		// --- PLAYBACK (playback ring -> Speaker) ---
		if pOutputSample != nil && framecount > 0 {
			floatCount := len(pOutputSample) / 4
			if frames, actualChannels := deviceFrames(floatCount, framecount); frames > 0 {
				outSamples := unsafe.Slice((*float32)(unsafe.Pointer(&pOutputSample[0])), floatCount)

				// Lock-free drain: this callback is the ring's only consumer,
				// so it never waits on a mutex held by WriteFrame/Wails.
				bridge.drainPlayback(outSamples, frames, actualChannels)
			}
		}
	}

	callbacks := malgo.DeviceCallbacks{
		Data: onRecvFrames,
	}

	device, err := malgo.InitDevice(malgoCtx.Context, deviceConfig, callbacks)
	if err != nil {
		malgoCtx.Free()
		return nil, fmt.Errorf("failed to init malgo device: %w", err)
	}
	bridge.device = device

	return bridge, nil
}

// deviceFrames derives the usable frame count and channel count from a malgo
// buffer: floatCount is the interleaved sample count and framecount the
// per-channel frame count. It returns zero frames when there is nothing to
// process - in particular when framecount == 0, which would otherwise divide
// by zero - and it never reports more frames than the buffer actually holds.
// Both the capture and playback halves of the realtime callback go through it.
// (D-AUDIOCAP-001)
func deviceFrames(floatCount int, framecount uint32) (frames, actualChannels int) {
	if framecount == 0 || floatCount == 0 {
		return 0, 0
	}
	actualChannels = floatCount / int(framecount)
	if actualChannels == 0 {
		actualChannels = 1
	}
	return min(int(framecount), floatCount/actualChannels), actualChannels
}

func (b *LiveAudioBridge) Start() error {
	return b.device.Start()
}

// SetMuted enables/disables local microphone muting. Thread-safe: it may be
// called from the Wails binding goroutine while ReadFrame runs in meowcaller.
// (CALL-001)
func (b *LiveAudioBridge) SetMuted(muted bool) {
	b.muted.Store(muted)
}

// IsMuted reports the current local microphone mute state. (CALL-001)
func (b *LiveAudioBridge) IsMuted() bool {
	return b.muted.Load()
}

// muteFrame is a pure helper: when muted it returns a fresh all-zero slice of
// the same length, otherwise it returns the input unchanged. The input is
// never mutated so the capture buffer/comfort-noise producer stays untouched.
// (CALL-001)
func muteFrame(frame []float32, muted bool) []float32 {
	if !muted {
		return frame
	}
	return make([]float32, len(frame))
}

// ---------------------------------------------------------
// meowcaller.AudioSource Implementation
// ---------------------------------------------------------

// Lock-free microphone capture ring (D-AUDIOCAP-001)
const (
	// captureRingSamples bounds the mic jitter buffer: a power of two so ring
	// indices wrap with a mask. 16384 samples is ~1.02s at 16kHz, enough to
	// absorb scheduling jitter while keeping a stalled reader from hoarding
	// unbounded audio.
	captureRingSamples = 16384

	// captureBacklogSamples caps how much mic audio ReadFrame lets pile up
	// before it skips ahead to the newest samples. The old append buffer
	// trimmed itself down to ten 60ms frames once it passed fifty, so ten
	// frames is the steady-state bound it converged to.
	captureBacklogSamples = frameSamples * 10

	// captureChunk bounds the stack scratch used to downmix inside the
	// realtime callback, mirroring playbackChunk.
	captureChunk = 256

	// captureLogEvery keeps the mic diagnostic at roughly its old two-second
	// cadence now that it runs from ReadFrame (one 60ms frame per call)
	// instead of from the ~10ms device callback.
	captureLogEvery = 33
)

// writeCapture downmixes interleaved device samples to mono in fixed stack
// chunks, enqueues them into the capture ring and wakes ReadFrame. It runs on
// the malgo realtime thread: it never locks (the consumer owns the other side
// of the ring) and never allocates. (D-AUDIOCAP-001)
func (b *LiveAudioBridge) writeCapture(raw []float32, frames, actualChannels int) {
	var mono [captureChunk]float32
	for i := 0; i < frames; i += captureChunk {
		n := min(captureChunk, frames-i)
		for j := 0; j < n; j++ {
			var sum float32
			for c := 0; c < actualChannels; c++ {
				sum += raw[(i+j)*actualChannels+c]
			}
			mono[j] = sum / float32(actualChannels)
		}
		b.capture.write(mono[:n])
	}

	// Coalescing wake-up: the channel holds at most one pending token, so the
	// callback never blocks even when ReadFrame is not waiting.
	select {
	case b.captureNotify <- struct{}{}:
	default:
	}
}

// waitForCapture blocks until the capture ring holds at least n samples,
// returning false if the bridge closed first. Wake-ups come from the realtime
// producer via captureNotify and from Close via done; both are checked around
// the ring's atomic indices, so a wake-up cannot be lost.
func (b *LiveAudioBridge) waitForCapture(n int) bool {
	for {
		if b.capture.queued() >= n {
			return true
		}
		if b.isClosed.Load() {
			return false
		}
		select {
		case <-b.captureNotify:
		case <-b.done:
			return false
		}
	}
}

// fillComfortNoise writes the faint 400Hz sine that keeps OPUS out of DTX
// mode (1-byte packets stall some WhatsApp clients' jitter buffers and show
// 'Reconnecting...'). It runs on the consumer side only.
func (b *LiveAudioBridge) fillComfortNoise(frame []float32) {
	for i := range frame {
		frame[i] = float32(math.Sin(b.phase) * 0.005) // 0.5% volume
		b.phase += 2.0 * math.Pi * 400.0 / float64(sampleRate)
	}
	if b.phase > 2.0*math.Pi {
		b.phase -= 2.0 * math.Pi
	}
}

// ReadFrame is called by meowcaller to grab exactly 960 samples (60ms at 16kHz)
// to encode and send to WhatsApp via the MLow codec.
func (b *LiveAudioBridge) ReadFrame() ([]float32, error) {
	// Consumer-side lock only: it serializes concurrent ReadFrame callers
	// (and guards phase/logCounter) while the realtime callback stays
	// lock-free. (D-AUDIOCAP-001)
	b.readMu.Lock()
	defer b.readMu.Unlock()

	if b.isClosed.Load() {
		return nil, fmt.Errorf("audio bridge closed")
	}

	frame := make([]float32, frameSamples)
	if !b.waitForCapture(frameSamples) {
		// Closed while waiting: return one last comfort-noise frame and
		// report the close on the next call, as before.
		b.fillComfortNoise(frame)
		return muteFrame(frame, b.muted.Load()), nil
	}

	// Prevent backlog bloat if the OS mic is faster than WhatsApp network
	// pacing: skip stale samples and keep the newest ten frames. Skipping is
	// consumer-side only, so the producer's indices are never touched.
	if queued := b.capture.queued(); queued > captureBacklogSamples {
		b.capture.skip(queued - captureBacklogSamples)
	}
	b.capture.read(frame)

	b.logCounter++
	if b.logCounter%captureLogEvery == 0 { // Every ~2 seconds
		var sumSquare float64
		for _, v := range frame {
			sumSquare += float64(v * v)
		}
		log.Printf("[AudioBridge] Mic Capture Active: frames=%d, channels=%d, RMS Volume=%.5f",
			len(frame), channels, math.Sqrt(sumSquare/float64(len(frame))))
	}

	// Apply local mute at the very last step so BOTH the captured-audio path
	// and the comfort-noise path are silenced. The ring has already been
	// drained and bloat-trimmed above, so muting never stalls the queue or
	// changes pacing. (CALL-001)
	return muteFrame(frame, b.muted.Load()), nil
}

// ---------------------------------------------------------
// meowcaller.AudioSink Implementation
// ---------------------------------------------------------

// WriteFrame is called by meowcaller with decrypted samples from WhatsApp.
// It is the playback ring's only producer, so the hand-off to the malgo
// realtime callback is a lock-free SPSC write. (D-AUDIOJIT-001)
func (b *LiveAudioBridge) WriteFrame(frame []float32) error {
	if b.isClosed.Load() {
		return fmt.Errorf("audio bridge closed")
	}

	// The ring is bounded (playbackRingSamples). When it is full the whole
	// frame is dropped rather than splitting it or overwriting unread audio.
	b.playback.write(frame)

	return nil
}

// Close gracefully releases OS audio hardware. Idempotent: the atomic CAS
// ensures the device/context are released exactly once even under concurrent
// callers. (D-AUD-004f)
func (b *LiveAudioBridge) Close() error {
	if !b.isClosed.CompareAndSwap(false, true) {
		return nil
	}
	// Wake a ReadFrame parked on captureNotify. done is closed after the CAS,
	// so a waiting ReadFrame either sees isClosed at its next check or
	// receives on done; it cannot miss both. (D-AUDIOCAP-001)
	if b.done != nil {
		close(b.done)
	}

	if b.device != nil {
		b.device.Uninit()
	}
	if b.malgoCtx != nil {
		b.malgoCtx.Free()
	}
	return nil
}

// ---------------------------------------------------------
// Lock-free speaker jitter buffer (D-AUDIOJIT-001)
// ---------------------------------------------------------

// playbackRingSamples bounds the speaker jitter buffer so playback latency
// cannot grow without bound when the OS speaker falls behind the network.
// Upstream first capped its playout queue at 100 ms (cd56ddc:
// maxBufFrames = SampleRate/10) and then replaced the queue with a
// power-of-two SPSC ring (1eed1ba: playoutSamples = 2048). 1600 samples is
// exactly 100 ms at 16 kHz; 2048 is the next power of two (~128 ms), which
// keeps index wrap a cheap mask instead of a modulo.
const playbackRingSamples = 2048

// playbackChunk bounds the stack scratch used to drain the ring inside the
// realtime callback. Mono samples are read in fixed chunks and upmixed into
// the interleaved device buffer, so the callback allocates nothing.
const playbackChunk = 256

// drainPlayback moves queued speaker samples into the interleaved output
// buffer, upmixing mono to actualChannels. It runs only on the malgo realtime
// thread and never locks or allocates: underflow is padded with silence.
func (b *LiveAudioBridge) drainPlayback(outSamples []float32, frames, actualChannels int) {
	var mono [playbackChunk]float32
	for i := 0; i < frames; i += playbackChunk {
		n := min(playbackChunk, frames-i)
		got := b.playback.read(mono[:n])
		clear(mono[got:n])
		for j := 0; j < n; j++ {
			for c := 0; c < actualChannels; c++ {
				outSamples[(i+j)*actualChannels+c] = mono[j]
			}
		}
	}
}

// pcmRing is a single-producer/single-consumer ring of float32 PCM samples.
// The producer is WriteFrame (meowcaller's playback goroutine) and the
// consumer is the malgo realtime callback. Free-running uint32 indices stored
// with sync/atomic keep both sides wait-free: no mutex is ever shared with the
// audio thread. When full, write drops the incoming frame entirely
// (drop-newest, matching upstream 1eed1ba); it never overwrites unread audio.
type pcmRing struct {
	buf     []float32
	mask    uint32
	in, out atomic.Uint32
}

func newPCMRing(n int) *pcmRing {
	size := 1
	for size < n {
		size *= 2
	}
	return &pcmRing{buf: make([]float32, size), mask: uint32(size - 1)}
}

// used returns the number of queued samples. The indices are free-running, so
// in-out wraps correctly modulo 2^32; a difference larger than the capacity
// can only come from a wrapped counter and is clamped.
func (r *pcmRing) used(in, out uint32) int {
	n := in - out
	if n > uint32(len(r.buf)) {
		return len(r.buf)
	}
	return int(n)
}

// queued returns how many samples are currently waiting in the ring.
func (r *pcmRing) queued() int {
	return r.used(r.in.Load(), r.out.Load())
}

// skip discards up to n queued samples by advancing the consumer index. It is
// called from the consumer only; the producer's index is never touched, so
// the SPSC ownership rule is preserved.
func (r *pcmRing) skip(n int) int {
	out := r.out.Load()
	n = min(n, r.used(r.in.Load(), out))
	r.out.Store(out + uint32(n))
	return n
}

// write enqueues src unless the whole slice does not fit, in which case the
// frame is dropped. Called from the producer only.
func (r *pcmRing) write(src []float32) {
	in := r.in.Load()
	if len(src) > len(r.buf)-r.used(in, r.out.Load()) {
		return
	}
	start := int(in & r.mask)
	n := copy(r.buf[start:], src)
	copy(r.buf, src[n:])
	r.in.Store(in + uint32(len(src)))
}

// read dequeues up to len(dst) samples into dst in order and returns how many
// were written; the caller pads the remainder. Called from the consumer only.
func (r *pcmRing) read(dst []float32) int {
	out := r.out.Load()
	n := min(len(dst), r.used(r.in.Load(), out))
	start := int(out & r.mask)
	c := copy(dst[:n], r.buf[start:])
	copy(dst[c:n], r.buf[:n-c])
	r.out.Store(out + uint32(n))
	return n
}
