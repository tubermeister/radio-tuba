package main

import (
	"bytes"
	_ "embed" // needed by go:embed, though nothing calls it
	"fmt"
	"math/rand/v2"
	"os/exec"
	"strconv"
	"strings"

	"radio-tuba/internal/radio/audio"
)

//go:embed crackle.wav
var crackle []byte

// crackleSeconds is how long crackle.wav is
const crackleSeconds = 30

// ageing is the ffmpeg filter graph that makes the on-air version of a note:
// three chains joined by ";", where "," passes the sound from one filter to
// the next. [0:a] is ffmpeg's first input, the voice, and [1:a] its second,
// the crackle. [voice] and [noise] name what the first two chains make, so
// the last one can mix them.
var ageing = strings.Join([]string{
	// ffmpeg commands to age the voice
	// only the middle of the range, roughly 250 Hz to 3.5 kHz, and 6 dB more around
	// 1.5 kHz for the horn's honk
	// loudnorm evens out the level, so the crackle sits the same distance
	// under a quiet note as a loud one, at sensible levels that leave room
	// for the crackle
	// the station brings the note up to -16 LUFS anyway
	"[0:a]highpass=f=250,lowpass=f=3500,equalizer=f=1500:t=q:w=1:g=6,loudnorm=I=-20:TP=-3:LRA=11[voice]",
	// the crackle at the record's own level
	"[1:a]volume=1[noise]",
	// the two mixed together, ending with the voice (duration=first)
	// normalize=0 adds them as they are: by default amix divides each input
	// by the number of inputs, which would halve the voice
	"[voice][noise]amix=inputs=2:duration=first:normalize=0",
}, ";")

// age writes the on-air version of the note to p.aged.
// p.clip is left as it was.
func (p *panel) age() error {
	// a random second to start the crackle from, so no two notes crackle alike
	// at least maxSeconds before the end, the longest a note can be, so the
	// crackle never runs out partway through
	start := rand.IntN(crackleSeconds - maxSeconds + 1)

	cmd := exec.Command("ffmpeg",
		"-hide_banner", "-loglevel", "error", // only real errors printed
		"-i", p.clip, // input 0: the voice
		// input 1: the crackle, on stdin (pipe:0)
		// -ss applies to the -i after it; a pipe can't seek, so the seconds
		// before start are read and thrown away
		"-ss", strconv.Itoa(start), "-i", "pipe:0",
		"-filter_complex", ageing,
		// output: the station's format, the same as the recording
		"-ac", strconv.Itoa(audio.Channels),
		"-ar", strconv.Itoa(audio.SampleRate),
		"-c:a", "pcm_s16le",
		// a separate file, as ffmpeg can't write over a file it's reading
		// -y overwrites the last note's: without it ffmpeg would ask first,
		// and with stdin carrying the crackle, it gives up instead
		"-y", p.aged,
	)
	// stdin carries the crackle: unlike the recording, nothing here needs the q key
	cmd.Stdin = bytes.NewReader(crackle)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr // ffmpeg explains failures here, kept for the error
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ageing failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
