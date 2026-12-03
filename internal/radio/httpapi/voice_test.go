package httpapi

import (
	"bytes"
	"encoding/binary"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"radio-tuba/internal/radio/audio"
)

// newVoice returns the voice handler with small limits, so the tests' notes
// can be small too. At most 100,000 bytes, and a second long. say stands in
// for playout's Say.
func newVoice(say func(mp3 []byte) bool) http.Handler {
	v := &Voice{
		MaxBytes:    100_000,
		MaxDuration: time.Second,
		Say:         say,
		Logger:      slog.New(slog.DiscardHandler),
	}
	return v.Handler()
}

// send makes a request to /voice, as the voice panel would, and returns the
// response.
func send(h http.Handler, method string, body []byte) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(method, "/voice", bytes.NewReader(body)))
	return rr
}

// tone returns a WAV of a 440 Hz tone, 16-bit mono, seconds long. A tone,
// not zeros, because the loudness filter can't encode pure digital silence
// (see audio.EncodeMP3).
func tone(t *testing.T, seconds float64, sampleRate int) []byte {
	t.Helper()
	samples := make([]int16, int(seconds*float64(sampleRate)))
	for i := range samples {
		samples[i] = int16(8000 * math.Sin(2*math.Pi*440*float64(i)/float64(sampleRate)))
	}
	dataSize := uint32(2 * len(samples))

	// The 44-byte header, a RIFF chunk holding a "fmt " chunk and a "data" chunk
	// binary.Write writes the fields in order, little-endian
	header := struct {
		RIFF          [4]byte
		Size          uint32
		WAVE, Fmt     [4]byte
		FmtSize       uint32
		AudioFormat   uint16
		Channels      uint16
		SampleRate    uint32
		ByteRate      uint32
		BlockAlign    uint16
		BitsPerSample uint16
		Data          [4]byte
		DataSize      uint32
	}{
		RIFF: [4]byte{'R', 'I', 'F', 'F'}, Size: 36 + dataSize,
		WAVE: [4]byte{'W', 'A', 'V', 'E'}, Fmt: [4]byte{'f', 'm', 't', ' '},
		FmtSize: 16, AudioFormat: 1, Channels: 1,
		SampleRate: uint32(sampleRate), ByteRate: uint32(2 * sampleRate),
		BlockAlign: 2, BitsPerSample: 16,
		Data: [4]byte{'d', 'a', 't', 'a'}, DataSize: dataSize,
	}
	var wav bytes.Buffer
	if err := binary.Write(&wav, binary.LittleEndian, header); err != nil {
		t.Fatal(err)
	}
	if err := binary.Write(&wav, binary.LittleEndian, samples); err != nil {
		t.Fatal(err)
	}
	return wav.Bytes()
}

// A note that can't or shouldn't play is turned away before it reaches
// playout, with a reason saying why. None of these need ffmpeg: every check
// comes before the encoding.
func TestVoiceTurnsAwayBadNotes(t *testing.T) {
	tests := []struct {
		name     string
		method   string
		body     []byte
		wantCode int
		wantBody string // part of the reason given
	}{
		{"not a WAV", "POST", []byte("not a WAV"), http.StatusBadRequest, "couldn't decode"},
		// 2 s at 44.1 kHz is about 176 KB so over the byte limit
		{"too big", "POST", tone(t, 2, 44_100), http.StatusRequestEntityTooLarge, "too big"},
		// 1.5 s at 8 kHz is only 24 KB but it's over the time limit
		{"too long", "POST", tone(t, 1.5, 8_000), http.StatusRequestEntityTooLarge, "too long"},
		{"only POST", "GET", nil, http.StatusMethodNotAllowed, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newVoice(func([]byte) bool {
				t.Error("a note that should have been turned away reached playout")
				return true
			})
			rr := send(h, tt.method, tt.body)
			if rr.Code != tt.wantCode || !strings.Contains(rr.Body.String(), tt.wantBody) {
				t.Errorf("got %d %q; want %d with %q", rr.Code, rr.Body.String(), tt.wantCode, tt.wantBody)
			}
		})
	}
}

// A good note is encoded and handed to playout, which has room for one: the
// next is turned away until the first has played.
func TestVoiceHandsOneNoteToPlayout(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg isn't installed")
	}
	var waiting [][]byte
	h := newVoice(func(mp3 []byte) bool {
		if len(waiting) == 1 {
			return false // like playout, w/ one note waiting at a time
		}
		waiting = append(waiting, mp3)
		return true
	})
	note := tone(t, 0.5, 44_100)

	if rr := send(h, "POST", note); rr.Code != http.StatusAccepted {
		t.Fatalf("first note: got %d %q; want 202", rr.Code, rr.Body.String())
	}
	if rr := send(h, "POST", note); rr.Code != http.StatusTooManyRequests {
		t.Errorf("second note: got %d; want 429", rr.Code)
	}
	// playout must get the station's MP3, not the WAV the note came in as
	if len(waiting) != 1 || audio.FirstFrame(waiting[0]) != 0 {
		t.Errorf("playout got %d note(s); want 1, an MP3 starting on a frame", len(waiting))
	}
}
