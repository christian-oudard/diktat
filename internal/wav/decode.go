package wav

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Read reads any audio file as 16 kHz mono, which is what every model here
// takes. A 16 kHz WAV is read directly and anything else goes through ffmpeg.
//
// Worth shelling out for, because a recording arrives as whatever the thing
// that made it writes: a phone gives .m4a, a screen recorder gives .mkv, and
// the workshop this was built for arrived as .ac3 and .opus. Converting by hand
// first is a step to get wrong -- the wrong rate, or a stereo file kept in
// stereo -- and it is a step ffmpeg does not need help with.
func Read(path string) ([]float32, error) {
	if strings.EqualFold(filepath.Ext(path), ".wav") {
		samples, rate, err := ReadWAV(path)
		if err != nil || rate == SampleRate {
			return samples, err
		}
	}
	// Raw floats rather than a WAV, since a WAV written to a pipe carries a
	// length nobody knew yet in its header.
	args := []string{"-v", "error", "-i", path, "-map", "0:a:0"}
	discrete, err := discreteChannels(path)
	if err != nil {
		return nil, err
	}
	if discrete > 0 {
		terms := make([]string, discrete)
		for i := range terms {
			terms[i] = fmt.Sprintf("%g*c%d", 1/float64(discrete), i)
		}
		args = append(args, "-af", "pan=mono|c0="+strings.Join(terms, "+"))
	}
	cmd := exec.Command("ffmpeg", append(args,
		"-ac", "1", "-ar", strconv.Itoa(SampleRate), "-f", "f32le", "-")...)
	var out, errs bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errs
	if err := cmd.Run(); err != nil {
		if _, missing := err.(*exec.Error); missing {
			return nil, fmt.Errorf("%s is not a 16 kHz WAV, and ffmpeg is not installed to convert it", path)
		}
		return nil, fmt.Errorf("ffmpeg %s: %v: %s", path, err, strings.TrimSpace(errs.String()))
	}
	raw := out.Bytes()
	samples := make([]float32, len(raw)/4)
	for i := range samples {
		samples[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
	}
	if len(samples) == 0 {
		return nil, fmt.Errorf("%s has no audio", path)
	}
	return samples, nil
}

// discreteChannels is how many channels the file's audio has when they are not
// labelled as speakers, which is what `diktat record` writes for a microphone
// array, and 0 when they are. ffmpeg mixes labelled channels to mono by what
// each speaker is for, which is right for a film. Left to mix unlabelled ones
// it guesses a surround layout from the count and leaves out whichever channel
// that makes the subwoofer: the third microphone of three, the fourth of six.
// So these are averaged, every channel alike.
func discreteChannels(path string) (int, error) {
	cmd := exec.Command("ffprobe", "-v", "error", "-select_streams", "a:0",
		"-show_entries", "stream=channels,channel_layout", "-of", "csv=p=0", path)
	var errs bytes.Buffer
	cmd.Stderr = &errs
	out, err := cmd.Output()
	if err != nil {
		if _, missing := err.(*exec.Error); missing {
			return 0, fmt.Errorf("%s is not a 16 kHz WAV, and ffmpeg is not installed to convert it", path)
		}
		return 0, fmt.Errorf("ffprobe %s: %v: %s", path, err, strings.TrimSpace(errs.String()))
	}
	channels, layout, _ := strings.Cut(strings.TrimSpace(string(out)), ",")
	if layout != "unknown" {
		return 0, nil
	}
	return strconv.Atoi(channels)
}
