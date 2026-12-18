package main

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	transcribe "github.com/handy-computer/transcribe.cpp/bindings/go"

	"github.com/christian-oudard/diktat/internal/audio"
)

// A word is every token from one that starts with a space to the next, timed
// from the first token's start to the last one's end, in samples.
func TestWordsOfTokens(t *testing.T) {
	ms := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }
	ws := wordsOf([]transcribe.Token{
		{Text: " Ch", Start: ms(1280), End: ms(1360)},
		{Text: "e", Start: ms(1280), End: ms(1360)},
		{Text: "ck", Start: ms(1360), End: ms(1440)},
		{Text: ",", Start: ms(1440), End: ms(1520)},
		{Text: " one", Start: ms(1600), End: ms(1680)},
	})
	want := []stamped{{"Check,", 20480, 24320}, {"one", 25600, 26880}}
	if len(ws) != 2 || ws[0] != want[0] || ws[1] != want[1] {
		t.Errorf("got %+v, want %+v", ws, want)
	}
}

// Off a terminal, a word is printed once the next one shows it is finished,
// and each sentence gets its own line.
func TestPrinterOneSentencePerLine(t *testing.T) {
	var out bytes.Buffer
	p := &printer{w: &out}
	words := func(texts ...string) []stamped {
		var ws []stamped
		for _, s := range texts {
			ws = append(ws, stamped{text: s})
		}
		return ws
	}
	p.show(words("Hello", "there."))
	if out.String() != "Hello" {
		t.Errorf("got %q, want only the finished word", out.String())
	}
	p.show(words("Hello", "there.", "How", "are"))
	p.close(words("Hello", "there.", "How", "are", "you?"))
	if want := "Hello there.\nHow are you?\n"; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
	if strings.Count(out.String(), "Hello") != 1 {
		t.Error("a word printed twice")
	}
}

// One second of sound, three of silence, then two of sound, with the words
// stamped as the streaming model stamps them: the second starting where the
// first ended, across the pause.
func pausedDocument(w io.Writer, first string) (*document, []stamped) {
	d := newDocument(w, "talk", func(f []int16, _ int) rune {
		for _, s := range f {
			if s != 0 {
				return '█'
			}
		}
		return ' '
	})
	sec := audio.SampleRate
	sound := make([]int16, 6*sec)
	for i := range sound {
		if i < sec || i >= 4*sec {
			sound[i] = 1000
		}
	}
	d.add(sound)
	return d, []stamped{{first, 0, sec}, {"next", sec, 5 * sec}, {"word.", 5 * sec, 6 * sec}}
}

// The pause is found in the sound rather than the stamps, and after a
// finished sentence it starts a paragraph, as in `diktat transcribe`.
func TestDocumentBreaksAtAPauseAfterASentence(t *testing.T) {
	var out bytes.Buffer
	d, words := pausedDocument(&out, "Hello.")
	d.show(words[:2])
	if want := "# talk\n\nHello."; out.String() != want {
		t.Errorf("got %q, want %q: only the finished word", out.String(), want)
	}
	d.close(words)
	if want := "# talk\n\nHello.\n\nnext word.\n"; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

func TestDocumentKeepsASentenceTogetherAcrossAPause(t *testing.T) {
	var out bytes.Buffer
	d, words := pausedDocument(&out, "Hello")
	d.close(words)
	if want := "# talk\n\nHello next word.\n"; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

// A transcript file that stops taking writes is reported rather than left
// short without a word.
func TestDocumentKeepsTheWriteError(t *testing.T) {
	d, words := pausedDocument(fullDisk{}, "Hello.")
	d.close(words)
	if d.err == nil {
		t.Error("a failed write went unreported")
	}
}
