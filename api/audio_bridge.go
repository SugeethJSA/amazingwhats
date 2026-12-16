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

	captureBuf  []float32
	captureMu   sync.Mutex
	captureCond *sync.Cond

	// playback is a lock-free SPSC ring of speaker PCM. WriteFrame is the
	// only producer; the malgo realtime callback is the only consumer. There
	// is deliberately no mutex: the audio thread must never wait on a lock
	// held by non-realtime code. (D-AUDIOJIT-001)
	playback *pcmRing

	// isClosed is read by ReadFrame (under captureMu), by WriteFrame, and
	// written by Close. An atomic.Bool avoids the data race that existed when
	// Close mutated it under captureMu while WriteFrame read it under
	// playbackMu. (D-AUD-004f)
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
		captureBuf: make([]float32, 0, frameSamples*10),
		playback:   newPCMRing(playbackRingSamples),
	}
	bridge.captureCond = sync.NewCond(&bridge.captureMu)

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
		// --- CAPTURE (Mic -> captureBuf) ---
		if pInputSamples != nil {
			floatCount := len(pInputSamples) / 4
			rawSamples := unsafe.Slice((*float32)(unsafe.Pointer(&pInputSamples[0])), floatCount)

			actualChannels := floatCount / int(framecount)
			if actualChannels == 0 {
				actualChannels = 1
			}

			// Downmix to Mono if OS fed us Stereo/Multichannel
			mono := make([]float32, framecount)
			var sumSquare float64
			for i := 0; i < int(framecount); i++ {
				var sum float32
				for c := 0; c < actualChannels; c++ {
					sum += rawSamples[i*actualChannels+c]
				}
				val := sum / float32(actualChannels)
				mono[i] = val
				sumSquare += float64(val * val)
			}

			bridge.logCounter++
			if bridge.logCounter%100 == 0 { // Every ~2 seconds
				rms := math.Sqrt(sumSquare / float64(framecount))
				log.Printf("[AudioBridge] Mic Capture Active: frames=%d, channels=%d, RMS Volume=%.5f", framecount, actualChannels, rms)
			}

			bridge.captureMu.Lock()
			bridge.captureBuf = append(bridge.captureBuf, mono...)
			bridge.captureCond.Signal()
			bridge.captureMu.Unlock()
		}

		// --- PLAYBACK (playback ring -> Speaker) ---
		if pOutputSample != nil {
			floatCount := len(pOutputSample) / 4
			outSamples := unsafe.Slice((*float32)(unsafe.Pointer(&pOutputSample[0])), floatCount)

			actualChannels := floatCount / int(framecount)
			if actualChannels == 0 {
				actualChannels = 1
			}

			// Lock-free drain: this callback is the ring's only consumer, so
			// it never waits on a mutex held by WriteFrame/Wails.
			bridge.drainPlayback(outSamples, int(framecount), actualChannels)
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

// ReadFrame is called by meowcaller to grab exactly 960 samples (60ms at 16kHz)
// to encode and send to WhatsApp via the MLow codec.
func (b *LiveAudioBridge) ReadFrame() ([]float32, error) {
	b.captureMu.Lock()
	defer b.captureMu.Unlock()

	if b.isClosed.Load() {
		return nil, fmt.Errorf("audio bridge closed")
	}

	// Wait until the OS audio callback has filled captureBuf with at least one
	// full frame. The Cond is signalled from the malgo data callback every time
	// new samples arrive (roughly every 10ms on Windows), so this loop typically
	// returns within 60ms at most.
	for len(b.captureBuf) < frameSamples && !b.isClosed.Load() {
		b.captureCond.Wait()
	}

	frame := make([]float32, frameSamples)
	if len(b.captureBuf) >= frameSamples {
		copy(frame, b.captureBuf[:frameSamples])
		b.captureBuf = b.captureBuf[frameSamples:]
	} else {
		// INJECT COMFORT NOISE (Very faint 400Hz sine wave)
		// This prevents OPUS from entering DTX mode (1-byte packets) on absolute silence,
		// which causes some WhatsApp clients to stall their jitter buffer and show 'Reconnecting...'
		for i := range frameSamples {
			frame[i] = float32(math.Sin(b.phase) * 0.005) // 0.5% volume
			b.phase += 2.0 * math.Pi * 400.0 / float64(sampleRate)
		}
		if b.phase > 2.0*math.Pi {
			b.phase -= 2.0 * math.Pi
		}
	}

	// Prevent buffer bloat if OS mic is faster than WhatsApp network pacing
	if len(b.captureBuf) > frameSamples*50 {
		b.captureBuf = b.captureBuf[len(b.captureBuf)-frameSamples*10:]
	}

	// Apply local mute at the very last step so BOTH the captured-audio path
	// and the comfort-noise path are silenced. The capture buffer has already
	// been drained and bloat-trimmed above, so muting never stalls the queue or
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
	// Hold captureMu while broadcasting so a ReadFrame that checked the flag
	// before it was set cannot miss the wake-up (it releases captureMu in Wait).
	b.captureMu.Lock()
	b.captureCond.Broadcast() // Wake up any pending ReadFrame calls
	b.captureMu.Unlock()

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
