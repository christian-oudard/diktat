// Package audio captures 16kHz audio via miniaudio (malgo).
package audio

import (
	"encoding/binary"
	"fmt"
	"sync"
	"time"

	"github.com/gen2brain/malgo"

	"github.com/christian-oudard/diktat/internal/wav"
)

// SampleRate is 16 kHz mono, what moonshine and whisper both expect.
const SampleRate = wav.SampleRate

// RunawayGuard bounds a single capture. It is not a policy about how long
// anyone may speak: how long an utterance may usefully be is the model's
// answer, and the daemon asks it. This is the backstop for a device that
// reports one frame rate and delivers another, where the buffer would
// otherwise grow until the machine noticed. An hour of 16 kHz mono float32 is
// 230 MB, which is survivable and far past any dictation. Samples past it are
// dropped.
const RunawayGuard = time.Hour

// maxSamples is that guard in samples of one channel. A var rather than a
// const so a test can shrink it: filling an hour-sized buffer for real would
// allocate 230 MB to prove a bounds check.
var maxSamples = SampleRate * int(RunawayGuard/time.Second)

// CallbackDeadline is how long a recording may run with not one callback
// before the device behind it is judged to have stopped. An open capture
// device delivers callbacks the whole time it is open, whether or not anybody
// is speaking, at a period of about ten milliseconds; this is fifty of those.
// Under it, an empty capture is a press too short to have collected one, which
// is what pressing the key twice quickly looks like.
const CallbackDeadline = 500 * time.Millisecond

// teardownWait is how long the audio stack needs to let go of a device after
// the last stream on it closes. Measured on PipeWire with a bluetooth headset:
// the card's profile drops between one and two seconds after diktat's stream
// goes away. Reopening inside that window would be handed the same dead
// transport back, which is the whole thing Rebuild exists to get rid of.
const teardownWait = 2 * time.Second

// Recorder owns a miniaudio context and capture device. Start begins
// accumulating samples; Stop returns and clears them.
type Recorder struct {
	ctx    *malgo.AllocatedContext
	device *malgo.Device

	// ch is the channel count asked for, 0 for the device's own. Once the
	// device is open it is the count delivered.
	ch int

	mu     sync.Mutex
	active bool
	buf    []int16
}

// NewRecorder initializes the miniaudio context and a 16kHz 16-bit capture
// device with the given number of channels, or 0 for every channel the device
// has. Samples arrive interleaved. Recording is gated by Start, which only
// arms the callback: the device runs and delivers audio for the whole session, and what Start
// changes is whether any of it is kept.
//
// So the audio stack sees a capture stream held open from daemon start to
// daemon exit, which pins a bluetooth headset into its headset profile the
// entire time. That is the right trade here, since renegotiating the profile
// costs a second or two and a dictation tool is always about to want the
// microphone, but see Rebuild for what it costs.
func NewRecorder(channels int) (*Recorder, error) {
	ctx, err := malgo.InitContext(nil, malgo.ContextConfig{}, nil)
	if err != nil {
		return nil, fmt.Errorf("init malgo context: %w", err)
	}

	r := &Recorder{ctx: ctx, ch: channels}
	if err := r.open(); err != nil {
		_ = ctx.Uninit()
		ctx.Free()
		return nil, err
	}
	return r, nil
}

// open initializes and starts a capture device on the current default input.
// Separate from NewRecorder because Rebuild does the same thing again, on the
// same context: the context is the audio backend, which is not what breaks.
func (r *Recorder) open() error {
	cfg := malgo.DefaultDeviceConfig(malgo.Capture)
	cfg.Capture.Format = malgo.FormatS16
	cfg.Capture.Channels = uint32(r.ch)
	cfg.SampleRate = SampleRate
	cfg.Alsa.NoMMap = 1

	dev, err := malgo.InitDevice(r.ctx.Context, cfg, malgo.DeviceCallbacks{Data: r.capture})
	if err != nil {
		return fmt.Errorf("init capture device: %w", err)
	}
	if err := dev.Start(); err != nil {
		dev.Uninit()
		return fmt.Errorf("start capture device: %w", err)
	}
	r.mu.Lock()
	r.device = dev
	r.ch = int(dev.CaptureChannels())
	r.mu.Unlock()
	return nil
}

// Channels is how many channels each frame of a capture holds.
func (r *Recorder) Channels() int { return r.ch }

// capture is the device callback, accumulating into buf while armed.
func (r *Recorder) capture(_, in []byte, frameCount uint32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.active {
		return
	}
	// Trust the frame count only as far as the buffer goes. This is a
	// callback from C during a dictation, so reading past the end is not an
	// error value, it is the daemon disappearing mid-sentence.
	if n := len(in) / 2 / r.ch; n < int(frameCount) {
		frameCount = uint32(n)
	}
	samples := make([]int16, int(frameCount)*r.ch)
	for i := range samples {
		samples[i] = int16(binary.LittleEndian.Uint16(in[2*i:]))
	}
	r.appendSamples(samples)
}

// Rebuild closes the capture device and opens a new one, which is how an
// input that has gone bit-exact silent comes back.
//
// What goes silent is a bluetooth headset's SCO link, and holding the device
// open is what exposes it: WirePlumber re-evaluates the card's profile
// whenever playback starts or stops, diktat's stream pins that profile, and
// the link can end up down on the host while the headset still holds it. The
// kernel says "SCO packet for unknown connection handle" once and nothing
// mentions it again. The source stays RUNNING and unmuted and delivers zeros
// for the rest of the session. Do not look for a cleaner signal in the
// stack's own state: bluez5.profile on the source node reads "off" while the
// link is dead, and reads "off" on a healthy one too.
//
// Closing the last stream on a device is what makes the audio stack tear the
// device down, and that teardown is the repair: on a bluetooth headset it
// drops the card's profile, so opening again negotiates a fresh HFP link in
// place of the dead one. Measured to be the same fix as bouncing the profile
// by hand with pactl, without diktat having to know that bluetooth, profiles
// or pactl exist.
//
// It cannot report whether the rebuild worked. Confirming that would mean
// listening to the new device and expecting signal, and a headset that gates
// its own silence to bit-exact zero gives none until someone speaks; see
// IsDead. What can be checked is the link itself, which internal/sco reads
// directly, and which the daemon looks at on a ticker: a rebuild that did not
// restore it leaves the link still missing.
//
// The caller must not be recording: the device the capture is arriving on is
// the one being closed.
func (r *Recorder) Rebuild() error {
	r.closeDevice()
	time.Sleep(teardownWait)
	return r.open()
}

// closeDevice stops the device before releasing it. Uninit alone tells the
// worker thread to exit and waits for it, but on PulseAudio that thread sits
// in a blocking main loop iteration that only incoming audio or Stop's wakeup
// ends. Once the sound server dies there is no audio, so Uninit would wait
// forever, and the server dying is one of the things Rebuild is for. Stop
// fails against a dead server, which is expected; it has still woken the loop.
//
// The device is forgotten here because reopening can fail, and a later Rebuild
// or Close must not free the same device twice.
func (r *Recorder) closeDevice() {
	if r.device == nil {
		return
	}
	_ = r.device.Stop()
	r.device.Uninit()
	r.mu.Lock()
	r.device = nil
	r.mu.Unlock()
}

// appendSamples accumulates up to maxSamples, dropping the rest. Callers hold
// r.mu.
func (r *Recorder) appendSamples(samples []int16) {
	room := maxSamples*r.ch - len(r.buf)
	if room <= 0 {
		return
	}
	if room < len(samples) {
		samples = samples[:room]
	}
	r.buf = append(r.buf, samples...)
}

// Start arms the recorder. Subsequent device callbacks accumulate into buf.
func (r *Recorder) Start() {
	r.mu.Lock()
	r.buf = r.buf[:0]
	r.active = true
	r.mu.Unlock()
}

// Drain returns the samples accumulated so far and keeps recording, for a
// caller that writes a capture out as it goes rather than holding all of it.
func (r *Recorder) Drain() []int16 {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.buf
	r.buf = nil
	return out
}

// Stop disarms the recorder and returns the accumulated samples.
func (r *Recorder) Stop() []int16 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.active = false
	out := r.buf
	r.buf = nil
	return out
}

// Close stops the device and releases the context.
func (r *Recorder) Close() {
	r.closeDevice()
	if r.ctx != nil {
		_ = r.ctx.Uninit()
		r.ctx.Free()
	}
}
