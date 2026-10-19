package audio

import (
	"encoding/binary"
	"testing"
)

// bytes packs samples the way the capture device delivers them.
func bytes16(samples ...int16) []byte {
	out := make([]byte, 2*len(samples))
	for i, s := range samples {
		binary.LittleEndian.PutUint16(out[2*i:], uint16(s))
	}
	return out
}

// The frame count comes from the audio stack and the buffer comes with it.
// Reading past the end of the buffer is a panic inside a callback from C,
// which is the daemon disappearing rather than an error anyone can handle.
func TestCaptureTrustsTheBufferNotTheCount(t *testing.T) {
	r := &Recorder{active: true, ch: 1}
	r.capture(nil, bytes16(1, 2), 1000) // says a thousand frames, brings two
	if got := len(r.Stop()); got != 2 {
		t.Errorf("kept %d samples, want the 2 that arrived", got)
	}
}

// Nothing is kept while the recorder is not armed: the device is held open for
// the whole session so a bluetooth headset stays in its headset profile, and
// everything said between dictations has to fall on the floor.
func TestCaptureIgnoresWhatIsNotRecorded(t *testing.T) {
	r := &Recorder{ch: 1}
	r.capture(nil, bytes16(1000, 2000), 2)
	if got := len(r.Stop()); got != 0 {
		t.Errorf("kept %d samples while disarmed, want none", got)
	}
}

// A recording keeps every channel the device delivers, interleaved, so a
// callback's frame count is in frames and not in samples.
func TestCaptureKeepsEveryChannel(t *testing.T) {
	r := &Recorder{active: true, ch: 2}
	r.capture(nil, bytes16(1, 2, 3, 4), 2)
	if got := len(r.Stop()); got != 4 {
		t.Errorf("kept %d samples of two stereo frames, want 4", got)
	}
}

// A short buffer is cut to whole frames, or every sample after it would land
// on the other channel.
func TestCaptureKeepsWholeFrames(t *testing.T) {
	r := &Recorder{active: true, ch: 2}
	r.capture(nil, bytes16(1, 2, 3), 1000)
	if got := len(r.Stop()); got != 2 {
		t.Errorf("kept %d samples, want the one whole frame of 2", got)
	}
}
