# Recording

`diktat record` captures the microphone and saves `recording-<date>.opus` in
the current directory. It keeps every channel the microphone delivers, at 16
kHz and 40 kbit/s a channel, so a laptop's pair of microphones is saved as
stereo. The level meter and the text below work on the channels mixed to one.

A microphone array of three channels or more is saved as discrete channels,
not as a speaker layout. Opus has layouts only for surround sound: none for
three or four channels, so those would not encode, and in the ones it has the
fourth channel is a subwoofer, which it low-passes. Reading the file back,
`diktat transcribe` averages discrete channels equally, because ffmpeg mixing
them to mono by itself guesses a surround layout from the count and leaves the
subwoofer's channel out.

Esc or Ctrl-C stops it and exits 0, as does SIGINT, SIGTERM, or closing the
terminal. Other keys, including arrows and other keys that begin with an escape
byte, are ignored and not echoed.

While it runs, it draws the input level as a row of blocks, one per 100 ms of
audio, that fills the terminal and wraps like text. Only speech draws: the
voice activity detector (fsmn-vad) decides which blocks are speech, and
everything else, a quiet room, a fan, a clap, draws blank. The detector
needs to hear a little past a block to decide it, so each block is drawn
0.2 s after its audio. `diktat model` fetches the detector with every model;
without it, `diktat record` refuses to start and says how to fetch it.

A block's height shows how hard somebody is speaking, measured against how they
have been speaking, so that the same voice draws the same height on any
microphone at any volume. Each block scores its level, the RMS of its 100 ms in
dBFS, plus 1.5 times its brightness: the energy left after the filter
`x[n] - 0.95 x[n-1]` relative to the block's whole energy, in dB. A voice pushed
harder gets brighter as well as louder, and the brightness keeps rising where a
microphone holds the level near clipping. The speaker's typical score is the
75th percentile of the speech blocks of the last 30 seconds; it draws in the
middle of the height `▄`, and each of the eight heights `▁`–`█` is 5 points, so
a score 10 above typical draws `▆` and 20 above it full height. The first
speech block sets the typical score. Every speech block draws at least `▁`, so
a whisper or a distant voice shows, though it is quieter than the scale.

A block in which any sample reached full scale, so the audio clipped, draws as
`╋`, speech or not.

## Text while recording

With `--text` or `-t`, it transcribes while it records, with the dictation
model, the one `diktat model` chose, which has to be one that streams. On the
menu that is parakeet-unified-en-0.6b. Words appear about a second after
they are said, once the model has settled on them, and do not change after
that. After Esc, the rest is transcribed and printed before the file is
reported saved.

The text is also written beside the recording, as
`<recording>_live_transcript.md`, in the layout of `diktat transcribe`'s
`_transcript.md` without the speaker labels: a heading, then paragraphs that
break at a pause of two seconds after a finished sentence. The model stamps a
word as starting where the word before it ended, so the pause is measured
from the words fitted to their sound, as the terminal draws them. Words go
into the file as they are finished, so it grows with the recording and a
crash keeps what was transcribed. It is a first draft: `diktat transcribe`
on the saved audio gives speaker labels, in a file of its own.

On a terminal, the text is drawn as rows of words with a level over every
column, taken from the audio that column stands for. A word's letters stand
for the word's own audio, stretched or squeezed to their width; the
punctuation and space between two words stand for the time between them, so
a pause draws blank where the text pauses, and words that run together draw
no gap. The model stamps a word as starting where the word before it ended,
even across a pause, and its end can be early by a few hundred milliseconds,
so each word is first fitted to its sound: the run of sound that ends at or
just after its stamped end, going back no further than the word before it. The levels are on the meter's scale, so
only speech draws.

The row being written is at the bottom. The meter blocks for the audio after
its last word carry on along its level line, one per 100 ms, as the meter
draws them, and those that do not fit wrap below its text. Each
new word is added to that row and replaces its blocks. When the next word
does not fit, the row is finished, and stays where it is as the next row
starts below it.

Not on a terminal, the words are printed as they are finished, one sentence
per line. The meter goes to stderr and the text to stdout, so `diktat record
--text > notes.txt` keeps the text and shows the meter unbroken.

Recording starts at once; text starts once the model has loaded. Esc before
then waits for it, so a short recording still gets its text; Ctrl-C while it
waits skips the text. With a dictation model that does not stream, or none
downloaded, `--text` refuses to start and says what to choose or fetch. If
transcribing fails, the text stops there and the recording carries on; the
error is printed after the file is saved. Speaker labels come afterwards:
`diktat transcribe` gives them from the saved file.
