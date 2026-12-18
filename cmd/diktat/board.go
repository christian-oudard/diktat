package main

import (
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"strings"
	"syscall"
	"unicode"
	"unsafe"

	"github.com/christian-oudard/diktat/internal/audio"
)

// board is the record meter with the words drawn under the levels of their
// own audio. The meter writes its blocks here, one rune per frame of the
// recording, and they go straight to the terminal. The bottom of the screen
// is the row being written, if there is one, and the blocks after its last
// word, which carry on along the row's level line and wrap below its text.
// When the words change, that area is cleared and drawn again; a row the next
// word does not fit on is finished, drawn above it, and never touched again.
type board struct {
	meter, text io.Writer
	width       func() int
	// recent holds all the audio a row still to be drawn can need.
	recent
	// blocks is every block the meter has drawn. Those from shown on are at
	// the bottom. If row is set, those before wrap are on the level line of
	// the row being written, and the rest below its text.
	blocks      []rune
	shown, wrap int
	row         bool
	// done is how many words are in finished rows, and prev is where the last
	// of them ends.
	done, prev int
}

func (b *board) Write(p []byte) (int, error) {
	r := []rune(string(p))
	b.blocks = append(b.blocks, r...)
	if at := b.wrap - (len(b.blocks) - len(r)); b.row && at >= 0 && at < len(r) {
		// Past the row's text, rather than wrapping onto it.
		_, err := fmt.Fprint(b.meter, string(r[:at])+"\n\n"+string(r[at:]))
		return len(p), err
	}
	return b.meter.Write(p)
}

// recent is the recording from sample base on, for fitting words to their
// sound.
type recent struct {
	// glyph draws a stretch of audio, centred on a sample, on the meter's
	// scale.
	glyph func([]int16, int) rune
	audio []int16
	base  int
}

func (r *recent) add(samples []int16) { r.audio = append(r.audio, samples...) }

// sound draws the audio from sample from to sample to.
func (r *recent) sound(from, to int) rune {
	at := func(i int) int { return min(max(i-r.base, 0), len(r.audio)) }
	return r.glyph(r.audio[at(from):at(to)], (from+to)/2)
}

// drop lets go of the audio before sample to.
func (r *recent) drop(to int) {
	if cut := to - r.base; cut > 0 {
		r.audio = slices.Clone(r.audio[min(cut, len(r.audio)):])
		r.base = to
	}
}

// show draws words, all of the text so far, in place of the bottom area.
func (b *board) show(words []stamped) {
	w := b.width()
	// Back to the top of the area. A row filled to the last column leaves the
	// cursor on it, so the blocks take up ceil(len/width) rows, and at least
	// the one the cursor is on.
	up := 0
	if !b.row {
		up = max((len(b.blocks)-b.shown+w-1)/w, 1) - 1
	} else if over := len(b.blocks) - b.wrap; over > 0 {
		up = max((over+w-1)/w, 1) + 1
	}
	if up > 0 {
		fmt.Fprintf(b.meter, "\x1b[%dA", up)
	}
	fmt.Fprint(b.meter, "\r\x1b[J")

	fit := audible(words[min(b.done, len(words)):], b.prev, b.sound)
	rows := wordRows(fit, w, b.sound)
	for ; len(rows) > 1; rows = rows[1:] {
		b.draw(rows[0])
		b.done += rows[0].words
		b.prev = fit[rows[0].words-1].end
		fit = fit[rows[0].words:]
	}
	end := b.prev
	if b.row = len(rows) == 1; b.row {
		end = fit[len(fit)-1].end
	}
	b.drop(b.prev)
	b.shown = min((end+frame/2)/frame, len(b.blocks))
	if !b.row {
		fmt.Fprint(b.meter, string(b.blocks[b.shown:]))
		return
	}
	r := rows[0]
	cols := len([]rune(r.levels))
	b.wrap = b.shown + w - cols
	inline := b.blocks[b.shown:min(b.wrap, len(b.blocks))]
	fmt.Fprintln(b.meter, r.levels+string(inline))
	fmt.Fprintln(b.text, r.text)
	if len(b.blocks) > b.wrap {
		fmt.Fprint(b.meter, string(b.blocks[b.wrap:]))
	} else {
		// Back to the end of the level line, where the next block goes.
		fmt.Fprintf(b.meter, "\x1b[2A\x1b[%dG", cols+len(inline)+1)
	}
}

func (b *board) draw(r row) {
	fmt.Fprintln(b.meter, r.levels)
	fmt.Fprintln(b.text, r.text)
}

// close ends the meter's last row, or moves past the row's text if the cursor
// is on its level line.
func (b *board) close() {
	if b.row && len(b.blocks) <= b.wrap {
		fmt.Fprint(b.meter, "\n\n")
	} else if len(b.blocks) > b.shown {
		fmt.Fprintln(b.meter)
	}
}

// columns is the width of the terminal on fd, or 0 if it is not one.
func columns(fd uintptr) int {
	var ws struct{ rows, cols, x, y uint16 }
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCGWINSZ,
		uintptr(unsafe.Pointer(&ws))); errno != 0 {
		return 0
	}
	return int(ws.cols)
}

// stamped is one word and where its audio is, in samples from the start of
// the recording.
type stamped struct {
	text       string
	start, end int
}

// row is one line of words and the levels drawn over it.
type row struct {
	levels, text string
	words        int
}

// wordWindow is the least audio a column is drawn from: a space between words
// that run together stands for no time at all, and draws the sound around
// that moment.
const wordWindow = audio.SampleRate / 50

// wordRows lays words out in rows of at most width columns, with a level over
// every column drawn from the audio that column stands for. A word's letters
// stand for its own audio, stretched or squeezed to their width; the
// punctuation and space between two words' letters stand for the time between
// them, so a pause draws blank where the text pauses.
func wordRows(words []stamped, width int, glyph func(from, to int) rune) []row {
	var rows []row
	for len(words) > 0 {
		n, w := 1, len([]rune(words[0].text))
		for n < len(words) && w+1+len([]rune(words[n].text)) <= width {
			w += 1 + len([]rune(words[n].text))
			n++
		}
		rows = append(rows, wordRow(words[:n], glyph))
		words = words[n:]
	}
	return rows
}

// audible fits each word's times to its sound, by the meter's own test of
// what is silent. The streaming model emits a word's tokens as soon as the
// word before it ends, looking ahead into audio it has not stamped yet, so a
// word's start is stamped across the pause before it; the punctuation after
// it lands on its sound, and its end can still be early. So a word ends where
// the sound running on from its stamped end stops, at the latest where the
// next word is stamped to start, and starts where the run of sound back from
// that end starts, at the earliest where the word before it ended, or for the
// first word lo. A word with no sound in it keeps its times.
func audible(words []stamped, lo int, glyph func(from, to int) rune) []stamped {
	out := slices.Clone(words)
	silent := func(from, to int) bool { return glyph(from, to) == heights[0] }
	for i, w := range out {
		end := w.end
		for end-wordWindow >= w.start && silent(end-wordWindow, end) {
			end -= wordWindow
		}
		if end-wordWindow < w.start {
			continue
		}
		hi := math.MaxInt
		if i > 0 {
			lo = out[i-1].end
		}
		if i+1 < len(out) {
			hi = out[i+1].start
		}
		for end+wordWindow <= hi && !silent(end, end+wordWindow) {
			end += wordWindow
		}
		start := end - wordWindow
		for start-wordWindow >= lo && !silent(start-wordWindow, start) {
			start -= wordWindow
		}
		out[i] = stamped{w.text, start, end}
	}
	return out
}

func wordRow(words []stamped, glyph func(from, to int) rune) row {
	// Anchors: each word's first and last letter at its start and end, with
	// time running linearly between them.
	var xs []float64
	var ts []int
	var text strings.Builder
	col := 0
	for i, w := range words {
		if i > 0 {
			text.WriteByte(' ')
			col++
		}
		r := []rune(w.text)
		lead, trail := 0, 0
		for lead < len(r) && unicode.IsPunct(r[lead]) {
			lead++
		}
		for trail < len(r)-lead && unicode.IsPunct(r[len(r)-1-trail]) {
			trail++
		}
		if lead+trail < len(r) {
			xs = append(xs, float64(col+lead), float64(col+len(r)-trail))
			ts = append(ts, w.start, w.end)
		}
		col += len(r)
		text.WriteString(w.text)
	}
	at := func(x float64) int {
		i := sort.SearchFloat64s(xs, x)
		switch {
		case len(xs) == 0:
			return 0
		case i == 0:
			return ts[0]
		case i == len(xs):
			return ts[len(ts)-1]
		}
		f := (x - xs[i-1]) / (xs[i] - xs[i-1])
		return ts[i-1] + int(f*float64(ts[i]-ts[i-1]))
	}
	levels := make([]rune, col)
	for x := range levels {
		from, to := at(float64(x)), at(float64(x+1))
		if to-from < wordWindow {
			mid := (from + to) / 2
			from, to = max(mid-wordWindow/2, 0), mid+wordWindow/2
		}
		levels[x] = glyph(from, to)
	}
	return row{string(levels), text.String(), len(words)}
}
