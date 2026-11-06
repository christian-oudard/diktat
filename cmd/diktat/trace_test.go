package main

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/christian-oudard/diktat/internal/audio"
	"github.com/christian-oudard/diktat/internal/silence"
)

// tone is a square wave at rms, which for a square wave is also its amplitude.
func tone(seconds float64, rms float64) []int16 {
	s := make([]int16, int(seconds*audio.SampleRate))
	for i := range s {
		v := int16(rms * 32767)
		if i%2 == 1 {
			v = -v
		}
		s[i] = v
	}
	return s
}

func db(d float64) float64 { return math.Pow(10, d/20) }

// sine is a 100 Hz wave at level dBFS.
func sine(level float64) []int16 {
	s := make([]int16, frame)
	for i := range s {
		s[i] = int16(db(level) * math.Sqrt2 * 32767 * math.Sin(2*math.Pi*float64(i)/160))
	}
	return s
}

// loudSpeech stands in for the detector: every 10 ms louder than -50 dBFS is
// speech.
func loudSpeech(samples []int16) ([]silence.Span, error) {
	const step = audio.SampleRate / 100
	var spans []silence.Span
	for i := 0; i+step <= len(samples); i += step {
		if blockLevel(samples[i:i+step]) < -50 {
			continue
		}
		at := func(n int) time.Duration { return time.Duration(n) * time.Second / audio.SampleRate }
		if n := len(spans); n > 0 && spans[n-1].End == at(i) {
			spans[n-1].End = at(i + step)
		} else {
			spans = append(spans, silence.Span{Start: at(i), End: at(i + step)})
		}
	}
	return spans, nil
}

// drawn feeds blocks to a trace, finishes it, and returns what it drew.
func drawn(t *testing.T, blocks ...[]int16) string {
	var out strings.Builder
	tr := newTrace(&out, loudSpeech)
	for _, b := range blocks {
		if err := tr.add(b); err != nil {
			t.Fatal(err)
		}
	}
	if err := tr.finish(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func repeat(n int, b []int16) [][]int16 {
	bs := make([][]int16, n)
	for i := range bs {
		bs[i] = b
	}
	return bs
}

func last(s string, n int) string {
	r := []rune(s)
	return string(r[len(r)-n:])
}

// The speaker's typical level draws at the middle height whatever it is.
func TestTraceCentresTypicalSpeech(t *testing.T) {
	for _, level := range []float64{-45, -20} {
		got := drawn(t, repeat(20, sine(level))...)
		if last(got, 1) != "▄" {
			t.Errorf("steady speech at %v dBFS drew %q, want it at the middle height", level, got)
		}
	}
}

// Each height is 5 dB from the speaker's typical level, and any speech draws
// at least the lowest.
func TestTraceDrawsRelativeToTypicalSpeech(t *testing.T) {
	bs := repeat(20, sine(-30))
	for _, level := range []float64{-30, -22, -12, -48} {
		bs = append(bs, sine(level))
	}
	if got := last(drawn(t, bs...), 4); got != "▄▆█▁" {
		t.Errorf("got %q, want %q", got, "▄▆█▁")
	}
}

// A voice pushed harder gets brighter as well as louder: at the same level, a
// bright block draws above a dull one.
func TestTraceDrawsBrighterHigher(t *testing.T) {
	bs := append(repeat(20, sine(-40)), tone(0.1, db(-40)))
	if got := last(drawn(t, bs...), 1); got != "█" {
		t.Errorf("a square wave at the typical level of a sine drew %q, want %q", got, "█")
	}
}

// What is not speech draws blank, however loud the speech around it.
func TestTraceBlanksAllButSpeech(t *testing.T) {
	got := drawn(t, sine(-80), sine(-30), tone(0.1, 0), sine(-30), sine(-60))
	if got != " ▄ ▄ " {
		t.Errorf("got %q, want %q", got, " ▄ ▄ ")
	}
}

// A block is drawn once the detector has heard 0.2 s past it, and the rest
// when the recording finishes.
func TestTraceDrawsAfterTheDetectorHasHeardPast(t *testing.T) {
	var out strings.Builder
	tr := newTrace(&out, loudSpeech)
	tr.add(tone(0.25, db(-26)))
	if got := out.String(); got != "" {
		t.Errorf("drew %q before hearing 0.2 s past a block", got)
	}
	tr.add(tone(0.05, db(-26)))
	if got := out.String(); got != "▄" {
		t.Errorf("got %q, want the first block", got)
	}
	tr.add(tone(0.05, db(-26)))
	tr.finish()
	if got := out.String(); got != "▄▄▄" {
		t.Errorf("got %q, want every whole block", got)
	}
}

func TestTraceMarksClipping(t *testing.T) {
	loud := tone(0.1, db(-6))
	low, high := tone(0.1, db(-6)), tone(0.1, db(-6))
	low[500], high[500] = -32768, 32767
	if got := drawn(t, sine(-80), loud, low, high); got != " ▄╋╋" {
		t.Errorf("got %q, want %q", got, " ▄╋╋")
	}
}

func TestBlockLevel(t *testing.T) {
	if got := blockLevel(tone(0.1, 0.1)); math.Abs(got-(-20)) > 0.01 {
		t.Errorf("blockLevel of a square wave at a tenth of full scale = %.2f, want -20", got)
	}
	if got := blockLevel(tone(0.1, 0)); !math.IsInf(got, -1) {
		t.Errorf("blockLevel of zeros = %v, want -Inf", got)
	}
}
