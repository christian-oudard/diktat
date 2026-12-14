package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"path/filepath"
	"testing"

	"github.com/christian-oudard/diktat/internal/audio"
	"github.com/christian-oudard/diktat/internal/wav"
)

func TestIsStop(t *testing.T) {
	for _, c := range []struct {
		in   string
		want bool
	}{
		{"\x1b", true},
		{"\x03", true},
		{"ab\x03", true},
		{"\x1b[A", false},
		{"\x1bOP", false},
		{"q", false},
		{"", false},
	} {
		if got := isStop([]byte(c.in)); got != c.want {
			t.Errorf("isStop(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

// A microphone array delivers whatever count it has, and none of its channels
// is a speaker. Every count must encode, and a voice on any one channel must
// survive the mix to mono that `diktat transcribe` reads the file through.
func TestEncoderKeepsEveryChannel(t *testing.T) {
	for channels := 1; channels <= 8; channels++ {
		for voiced := 0; voiced < channels; voiced++ {
			t.Run(fmt.Sprintf("%dch/voice on %d", channels, voiced), func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "out.opus")
				e, err := startEncoder(path, channels)
				if err != nil {
					t.Fatal(err)
				}
				frames := audio.SampleRate
				raw := make([]byte, 2*channels*frames)
				for i := 0; i < frames; i++ {
					s := int16(20000 * math.Sin(2*math.Pi*300*float64(i)/audio.SampleRate))
					binary.LittleEndian.PutUint16(raw[2*(i*channels+voiced):], uint16(s))
				}
				if _, err := e.in.Write(raw); err != nil {
					t.Fatalf("write: %v: %s", err, e.stderr())
				}
				if err := e.finish(); err != nil {
					t.Fatal(err)
				}
				mono, err := wav.Read(path)
				if err != nil {
					t.Fatal(err)
				}
				var sum float64
				for _, s := range mono {
					sum += float64(s) * float64(s)
				}
				// A full share of the mix is 20000/32768/channels at the
				// peak; a tenth of that leaves room for the codec.
				want := 20000.0 / 32768 / math.Sqrt2 / float64(channels) / 10
				if rms := math.Sqrt(sum / float64(len(mono))); rms < want {
					t.Errorf("rms %.5f after the mix to mono, want at least %.5f", rms, want)
				}
			})
		}
	}
}
