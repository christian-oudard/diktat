package main

import (
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/christian-oudard/diktat/internal/audio"
	"github.com/christian-oudard/diktat/internal/silence"
)

// heightStep is the score difference between neighbouring heights.
const heightStep = 5.0

// brightnessWeight is how much a block's brightness counts in its score. A
// voice pushed harder gets brighter as well as louder, and keeps getting
// brighter where a microphone holds its level near clipping.
const brightnessWeight = 1.5

// speechWindow is how many speech blocks the speaker's typical score is
// taken over: thirty seconds of speech, so a louder or quieter stretch moves
// the scale slowly enough to show as louder or quieter first.
const speechWindow = 300

// hearPast is how much audio after a block the detector hears before the
// block is drawn. Measured on a meeting recording, the detector's verdict on
// a block this far back from the end of its window agreed with a pass over
// the whole recording on every block, and on the newest block on 94%.
const hearPast = 2 * frame

// detectWindow is how much audio the detector is run over, ending at the
// newest sample: enough before the blocks being decided for it to tell their
// onset, and about 8 ms a run.
const detectWindow = 2 * audio.SampleRate

// frame is the span drawn as one character.
const frame = audio.SampleRate / 10

var heights = []rune(" ▁▂▃▄▅▆▇█")

// clipped is drawn for a block with a sample at full scale, where the audio
// was cut off rather than recorded.
const clipped = '╋'

// height maps a score to an index into heights, with the typical score in the
// middle of the fourth.
func height(score, typical float64) int {
	x := (score-typical)/heightStep + 3.5
	return int(math.Ceil(math.Max(1, math.Min(float64(len(heights)-1), x))))
}

// blockLevel is the RMS of a block in dBFS, -Inf for zeros.
func blockLevel(b []int16) float64 {
	var energy float64
	for _, s := range b {
		v := float64(s) / 32768
		energy += v * v
	}
	return 10 * math.Log10(energy/float64(len(b)))
}

// effort scores how hard a block was spoken: its level plus brightnessWeight
// times its brightness, the energy left after the pre-emphasis filter
// x[n] - 0.95 x[n-1] relative to the block's whole energy, in dB. Neither a
// microphone's gain nor its tone matters, since every score is read against
// the speaker's typical one.
func effort(b []int16, level float64) float64 {
	var energy, emphasised float64
	for i, s := range b {
		v := float64(s)
		energy += v * v
		if i > 0 {
			d := v - 0.95*float64(b[i-1])
			emphasised += d * d
		}
	}
	brightness := 10 * math.Log10(emphasised/float64(len(b)-1)/(energy/float64(len(b))))
	return level + brightnessWeight*brightness
}

// trace writes one block per 100 ms of audio, once the detector has decided
// whether it is speech, and leaves the wrapping to the terminal.
type trace struct {
	out    io.Writer
	speech func([]int16) ([]silence.Span, error)
	// heard is the audio from sample base on: the detector's window, and any
	// blocks still to be drawn.
	heard []int16
	base  int
	// voiced is, for every block drawn, whether it was speech.
	voiced []bool
	scores []float64 // of the last speechWindow speech blocks
}

func newTrace(out io.Writer, speech func([]int16) ([]silence.Span, error)) *trace {
	return &trace{out: out, speech: speech}
}

// typical is the speaker's usual score: the 75th percentile of the recent
// speech blocks, so the scale follows the voice rather than the microphone,
// and the quieter moments inside speech do not drag it down.
func (t *trace) typical() float64 {
	s := slices.Sorted(slices.Values(t.scores))
	return s[len(s)*3/4]
}

// glyph is how a stretch of audio centred on sample at draws on the meter's
// present scale, without moving it: a block as it is drawn, or the span of a
// word drawn over it. It is blank unless the block it is centred in was
// speech.
func (t *trace) glyph(f []int16, at int) rune {
	if len(f) == 0 {
		return heights[0]
	}
	if hasClipped(f) {
		return clipped
	}
	if k := at / frame; k >= len(t.voiced) || !t.voiced[k] {
		return heights[0]
	}
	level := blockLevel(f)
	if math.IsInf(level, -1) {
		return heights[0]
	}
	score := effort(f, level)
	if len(t.scores) == 0 {
		return heights[height(score, score)]
	}
	return heights[height(score, t.typical())]
}

func hasClipped(f []int16) bool {
	return slices.ContainsFunc(f, func(s int16) bool {
		return s == math.MaxInt16 || s == math.MinInt16
	})
}

// add takes more of the recording and draws every block the detector has now
// heard far enough past.
func (t *trace) add(samples []int16) error {
	t.heard = append(t.heard, samples...)
	return t.draw((t.base + len(t.heard) - hearPast) / frame)
}

// finish draws every whole block left, for when the recording has stopped.
func (t *trace) finish() error {
	return t.draw((t.base + len(t.heard)) / frame)
}

// draw draws the blocks up to block upTo.
func (t *trace) draw(upTo int) error {
	first := len(t.voiced)
	if upTo <= first {
		return nil
	}
	end := t.base + len(t.heard)
	from := max(min(first*frame, end-detectWindow), t.base)
	spans, err := t.speech(t.heard[from-t.base:])
	if err != nil {
		return err
	}
	var b strings.Builder
	for k := first; k < upTo; k++ {
		f := t.heard[k*frame-t.base : (k+1)*frame-t.base]
		t.voiced = append(t.voiced, inSpeech(spans, k*frame-from))
		if level := blockLevel(f); t.voiced[k] && !hasClipped(f) && !math.IsInf(level, -1) {
			t.scores = append(t.scores, effort(f, level))
			if len(t.scores) > speechWindow {
				t.scores = t.scores[1:]
			}
		}
		b.WriteRune(t.glyph(f, k*frame+frame/2))
	}
	keep := max(min(upTo*frame, end-detectWindow), t.base)
	t.heard = slices.Clone(t.heard[keep-t.base:])
	t.base = keep
	_, err = io.WriteString(t.out, b.String())
	return err
}

// inSpeech is whether most of the block starting at sample at is inside the
// spans.
func inSpeech(spans []silence.Span, at int) bool {
	sample := func(d time.Duration) int { return int(d * audio.SampleRate / time.Second) }
	in := 0
	for _, s := range spans {
		in += max(min(sample(s.End), at+frame)-max(sample(s.Start), at), 0)
	}
	return in > frame/2
}
