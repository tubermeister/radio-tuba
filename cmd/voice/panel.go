package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"radio-tuba/internal/radio/audio"
)

// maxSeconds is the longest note the panel records. The station refuses
// anything over its maxVoiceLength, 10.5 s: the extra half second is room for
// the MP3 encoder's padding, so a full 10 s recording still fits.
const maxSeconds = 10

// panel's methods are the panel's buttons: record, play, send and discard.
// The menu that presses them is in terminal.go, and neither needs to know
// how the other works.
type panel struct {
	url    string       // the station's voice endpoint
	mic    string       // the microphone, as ffmpeg's avfoundation names it
	clip   string       // where the recording goes: one at a time, so one path
	aged   string       // the version that goes on air, made from clip by age
	client *http.Client // with a Timeout: http.DefaultClient waits forever
}

// record records a note into p.clip, checks it, and ages it into p.aged. It
// returns how long the note is. ffmpeg stops recording after maxSeconds, or
// as soon as you press q.
func (p *panel) record() (time.Duration, error) {
	cmd := exec.Command("ffmpeg",
		"-hide_banner", "-loglevel", "error", // only print real errors
		// Input: avfoundation, macOS's capture devices, named "video:audio".
		// So ":default" means no camera, and the microphone chosen in System
		// Settings → Sound.
		"-f", "avfoundation", "-i", ":"+p.mic,
		// Output: at most maxSeconds of 16-bit WAV, at the station's rate and
		// channels. Mono 44.1 kHz also keeps 10 s at 882 KB, under the
		// station's 1 MB upload cap; stereo at 48 kHz would be over it.
		"-t", strconv.Itoa(maxSeconds),
		"-ac", strconv.Itoa(audio.Channels),
		"-ar", strconv.Itoa(audio.SampleRate),
		"-c:a", "pcm_s16le",
		// overwrite the last recording.
		"-y", p.clip,
	)
	// the terminal itself, so ffmpeg reads the q straight from the keyboard.
	cmd.Stdin = os.Stdin
	var stderr bytes.Buffer
	cmd.Stderr = &stderr // ffmpeg explains failures here; keep it for the error
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("recording failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	// check the recording as it came from the microphone. Once the crackle is
	// in, a silent one wouldn't look silent any more.
	length, err := p.check()
	if err != nil {
		return 0, err
	}
	if err := p.age(); err != nil {
		return 0, err
	}
	return length, nil
}

// check reads the recording back and returns how long it is, refusing ones
// that aren't worth sending. It uses the station's own WAV reader, so a
// recording that reads here will read there too.
func (p *panel) check() (time.Duration, error) {
	f, err := os.Open(p.clip)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	wav, err := audio.DecodeWAV(f)
	if err != nil {
		return 0, fmt.Errorf("reading the recording: %w", err)
	}
	samples, err := io.ReadAll(wav.Data)
	if err != nil {
		return 0, fmt.Errorf("reading the recording: %w", err)
	}
	if len(samples) == 0 {
		return 0, errors.New("nothing was recorded")
	}
	// A real microphone always hears a little hiss, so if every byte is 0,
	// ffmpeg got no sound at all
	if !slices.ContainsFunc(samples, func(b byte) bool { return b != 0 }) {
		return 0, errors.New("the recording is silent: is this app allowed the microphone? (System Settings → Privacy & Security → Microphone)")
	}
	bytesPerSecond := wav.SampleRate * wav.Channels * wav.BitsPerSample / 8
	return time.Duration(len(samples)) * time.Second / time.Duration(bytesPerSecond), nil
}

// play plays the note through the Mac's speakers, as it will go on air, and
// returns when it's finished.
func (p *panel) play() error {
	return exec.Command("afplay", p.aged).Run()
}

// send posts the aged note to the station. nil means it's queued to play
// after the current song. After an error the note is still here, to try
// again or discard.
func (p *panel) send() error {
	wav, err := os.ReadFile(p.aged)
	if err != nil {
		return err
	}
	// From a bytes.Reader, the request knows the body's length up front, so
	// it goes with a Content-Length header. From an open file it wouldn't,
	// and would be sent in chunks of unknown total size.
	resp, err := p.client.Post(p.url, "audio/wav", bytes.NewReader(wav))
	if err != nil {
		return fmt.Errorf("couldn't reach the station: %w", err)
	}
	defer resp.Body.Close()

	// The station's answers: see httpapi.Voice.
	switch resp.StatusCode {
	case http.StatusAccepted:
		return nil
	case http.StatusTooManyRequests:
		return errors.New("a note is already waiting to go on air: try again after the next song")
	case http.StatusRequestEntityTooLarge:
		return errors.New("the station says it's too long")
	}
	// anything else, show what the station said, or the start of it.
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
	return fmt.Errorf("the station said %s: %s", resp.Status, bytes.TrimSpace(body))
}

// discard deletes the note: the recording and its aged version. errors.Join
// tries both and reports whichever failed, or nil if neither did.
func (p *panel) discard() error {
	return errors.Join(os.Remove(p.clip), os.Remove(p.aged))
}
