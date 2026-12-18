package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/christian-oudard/diktat/internal/asr"
	"github.com/christian-oudard/diktat/internal/audio"
	"github.com/christian-oudard/diktat/internal/config"
	"github.com/christian-oudard/diktat/internal/flagset"
	"github.com/christian-oudard/diktat/internal/models"
	"github.com/christian-oudard/diktat/internal/phrase"
	"github.com/christian-oudard/diktat/internal/silence"
)

// runRecord captures from the microphone until Esc or Ctrl-C and writes the
// audio to the current directory as Opus, for `diktat transcribe` to take
// later. With --text, the live transcript goes beside it as Markdown. The capture is 16 kHz, what the models expect without resampling,
// with every channel the microphone has: two microphones a few centimetres
// apart hear a voice at different times and levels, which a mix to one
// discards for good.
//
// The audio goes to the encoder as it arrives, so the file grows on disk and
// memory stays flat however long the meeting runs. Closing the terminal ends
// the recording the way Esc does; a harder kill loses only the last moments.
func runRecord(args []string) {
	fs := flagset.New("record")
	var showText bool
	fs.BoolVar(&showText, "text", false, "print the text while recording")
	fs.BoolVar(&showText, "t", false, "shorthand for --text")
	fs.Parse(args)
	if fs.NArg() > 0 {
		log.Fatal("usage: diktat record [--text]")
	}
	// Before anything starts, so a missing model costs no recording.
	if showText {
		if err := checkTextModel(); err != nil {
			log.Fatal(err)
		}
	}
	if err := models.Check(models.Detector.Path()); err != nil {
		log.Fatalf("The level meter needs %v\nFetch it with: diktat model %s", err, config.StartModel())
	}
	det, err := phrase.LoadDetector()
	if err != nil {
		log.Fatal(err)
	}
	defer det.Close()
	out := time.Now().Format("recording-2006-01-02T15-04-05.opus")
	var txt *os.File
	if showText {
		txt, err = os.OpenFile(strings.TrimSuffix(out, ".opus")+"_live_transcript.md",
			os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			log.Fatal(err)
		}
	}

	rec, err := audio.NewRecorder(0)
	if err != nil {
		log.Fatalf("recorder: %v", err)
	}
	defer rec.Close()

	ch := rec.Channels()
	enc, err := startEncoder(out, ch)
	if err != nil {
		log.Fatalf("write %s: %v", out, err)
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)

	keys := make(chan struct{}, 1)
	restore, err := readStopKeys(keys)
	if err != nil {
		log.Fatalf("terminal: %v", err)
	}

	// The model loads beside the recording rather than before it, since a
	// recording is started when somebody starts talking. What is heard
	// meanwhile waits in rt and is fed first.
	var loaded chan *asr.Model
	var failed chan error
	if showText {
		loaded, failed = make(chan *asr.Model, 1), make(chan error, 1)
		go func() {
			m, err := loadTextModel()
			if err != nil {
				failed <- err
				return
			}
			loaded <- m
		}()
	}
	// textErr and meterErr are why the text or the meter stopped, said once
	// the recording is safe.
	var textErr, meterErr error
	var rt streamer[[]stamped]
	// On a terminal the meter and the text share the screen through a board,
	// which puts each word under its own blocks. Otherwise the text goes
	// where it was sent and the meter is never broken.
	var meter io.Writer = os.Stderr
	pr := &printer{w: os.Stdout}
	show := pr.show
	end := func(words []stamped) {
		pr.close(words)
		fmt.Fprintln(os.Stderr)
	}
	var bd *board
	if showText && columns(os.Stderr.Fd()) > 0 && columns(os.Stdout.Fd()) > 0 {
		bd = &board{meter: os.Stderr, text: os.Stdout,
			width: func() int { return columns(os.Stderr.Fd()) }}
		meter, show = bd, bd.show
		end = func(words []stamped) {
			if words != nil {
				bd.show(words)
			}
			bd.close()
		}
	}
	rec.Start()
	fmt.Fprintf(os.Stderr, "Recording to %s\n", out)
	if txt != nil {
		fmt.Fprintf(os.Stderr, "Transcribing to %s\n", txt.Name())
	}
	fmt.Fprintln(os.Stderr, "Press Esc to stop.")
	tr := newTrace(meter, func(samples []int16) ([]silence.Span, error) {
		return det.Speech(context.Background(), samples)
	})
	if bd != nil {
		bd.glyph = tr.glyph
	}
	var doc *document
	if txt != nil {
		doc = newDocument(txt, strings.TrimSuffix(out, ".opus"), tr.glyph)
		screenShow, screenEnd := show, end
		show = func(words []stamped) { screenShow(words); doc.show(words) }
		end = func(words []stamped) { screenEnd(words); doc.close(words) }
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	listen := time.NewTicker(listenEvery)
	defer listen.Stop()
	var n int
	write := func(samples []int16) {
		if err := binary.Write(enc.in, binary.LittleEndian, samples); err != nil {
			restore()
			log.Fatalf("write %s: %v: %s", out, err, enc.stderr())
		}
		n += len(samples) / ch
		mono := audio.Mix(samples, ch)
		if meterErr == nil {
			meterErr = tr.add(mono)
		}
		rt.add(mono)
		if bd != nil {
			bd.add(mono)
		}
		if doc != nil {
			doc.add(mono)
		}
	}
loop:
	for {
		select {
		case <-sig:
			break loop
		case <-keys:
			break loop
		case m := <-loaded:
			defer m.Close()
			rt.ready(feedText(m), finalizeText(m))
		case err := <-failed:
			textErr = err
		case <-ticker.C:
			write(rec.Drain())
		case <-listen.C:
			words, changed, err := rt.poll()
			if err != nil {
				textErr = err
			} else if changed {
				show(words)
			}
		}
	}
	write(rec.Stop())
	if meterErr == nil {
		meterErr = tr.finish()
	}
	restore()
	// Stopped before the models loaded: what was said is still to be
	// transcribed, so wait for them.
	if loaded != nil && rt.feed == nil && textErr == nil {
		select {
		case m := <-loaded:
			defer m.Close()
			rt.ready(feedText(m), finalizeText(m))
		case err := <-failed:
			textErr = err
		case <-sig:
		}
	}
	words, err := rt.finish()
	if err != nil {
		textErr = err
	}
	end(words)

	if err := enc.finish(); err != nil {
		log.Fatalf("write %s: %v", out, err)
	}
	fmt.Fprintf(os.Stderr, "Saved %s (%s)\n", out,
		(time.Duration(n) * time.Second / audio.SampleRate).Round(time.Second))
	if txt != nil {
		if doc.err != nil {
			log.Fatalf("write %s: %v", txt.Name(), doc.err)
		}
		if err := txt.Close(); err != nil {
			log.Fatal(err)
		}
		fmt.Fprintf(os.Stderr, "Saved %s\n", txt.Name())
	}
	if meterErr != nil {
		log.Printf("The level meter stopped partway: %v", meterErr)
	}
	if textErr != nil {
		log.Fatalf("The text stopped partway: %v", textErr)
	}
	if meterErr != nil {
		os.Exit(1)
	}
}

// readStopKeys sets the terminal on stdin to deliver keys as they are pressed,
// unechoed, and sends on keys for each Esc or Ctrl-C. Ctrl-C arrives as a byte
// rather than a signal, so it reaches only diktat: as a signal it also reaches
// whatever started diktat in the same terminal, and `go run` exits 1 on it
// after diktat has saved and exited 0. restore puts the terminal back.
//
// Without a terminal on stdin nothing is read, and only signals stop it.
func readStopKeys(keys chan<- struct{}) (restore func(), err error) {
	fd := os.Stdin.Fd()
	var old syscall.Termios
	if err := termios(fd, syscall.TCGETS, &old); err == syscall.ENOTTY {
		return func() {}, nil
	} else if err != nil {
		return nil, err
	}
	raw := old
	raw.Lflag &^= syscall.ICANON | syscall.ECHO | syscall.ISIG
	raw.Cc[syscall.VMIN], raw.Cc[syscall.VTIME] = 1, 0
	if err := termios(fd, syscall.TCSETS, &raw); err != nil {
		return nil, err
	}
	go func() {
		buf := make([]byte, 64)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil {
				return
			}
			if isStop(buf[:n]) {
				select {
				case keys <- struct{}{}:
				default:
				}
			}
		}
	}()
	return func() { termios(fd, syscall.TCSETS, &old) }, nil
}

// isStop reports whether one read from the terminal is Esc or holds a Ctrl-C.
// Esc is a lone escape byte: arrows and function keys begin with one too, but
// arrive with the rest of their sequence in the same read.
func isStop(b []byte) bool {
	return string(b) == "\x1b" || bytes.IndexByte(b, 0x03) >= 0
}

func termios(fd uintptr, req uintptr, t *syscall.Termios) error {
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req,
		uintptr(unsafe.Pointer(t))); errno != 0 {
		return errno
	}
	return nil
}

// encoder is ffmpeg turning raw samples on its stdin into Opus at 40 kbit/s a
// channel, about 18 MB an hour each.
//
// Mono was measured on eleven minutes of one speaker through
// parakeet-tdt-0.6b-v2: 24k and above changed the same 0.2% of words against
// the uncompressed audio and 12k twice that; speech and audio modes did not
// differ. 32k was the margin for what that did not cover: several speakers, a
// distant microphone, and the diarizers. A channel at 40k comes back as close
// to the original as mono at 32k does, measured on eight seconds of speech
// with each further channel delayed and given its own noise; less fell short
// with two channels at 48k and six at 192k.
//
// Past two channels the file is marked as discrete channels rather than a
// speaker layout. Opus otherwise takes only the surround layouts, which
// refuses three and four channels outright, and treats the fourth of six as a
// subwoofer: low-passed in the file and left out of a mix to mono.
type encoder struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	errs bytes.Buffer
}

func startEncoder(path string, channels int) (*encoder, error) {
	e := &encoder{}
	args := []string{"-v", "error", "-n",
		"-f", "s16le", "-ar", strconv.Itoa(audio.SampleRate),
		"-ac", strconv.Itoa(channels), "-i", "-",
		"-c:a", "libopus", "-b:a", fmt.Sprintf("%dk", 40*channels),
		"-application", "voip"}
	if channels > 2 {
		args = append(args, "-mapping_family", "255")
	}
	e.cmd = exec.Command("ffmpeg", append(args, path)...)
	e.cmd.Stderr = &e.errs
	// Its own process group, so Ctrl-C or a closed terminal reaches only
	// diktat, which then ends the file. Signalled with the rest of the group,
	// ffmpeg stops at once and the file is left empty or cut short.
	e.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := e.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	e.in = in
	if err := e.cmd.Start(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %w", err)
	}
	return e, nil
}

func (e *encoder) stderr() string { return strings.TrimSpace(e.errs.String()) }

// finish closes ffmpeg's input, which is what makes it write the end of the
// file, and waits for it.
func (e *encoder) finish() error {
	if err := e.in.Close(); err != nil {
		return err
	}
	if err := e.cmd.Wait(); err != nil {
		return fmt.Errorf("ffmpeg: %v: %s", err, e.stderr())
	}
	return nil
}
