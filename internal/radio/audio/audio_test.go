package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// The real file doesn't have every awkward case, so this builds one that
// does: an odd-sized chunk (so a padding byte follows it) before fmt, an
// 18-byte fmt chunk, and a chunk after data that mustn't be read as audio.
// It's stereo at 22,050 Hz, unlike the station, so the rate and channel
// count it reports can only have come from the file.
func TestDecodeWAVSkipsChunks(t *testing.T) {
	samples := []byte{1, 0, 2, 0, 3, 0, 4, 0} // four 16-bit samples: 1, 2, 3, 4
	file := wavFile(
		chunk("LIST", []byte("odd")), // 3 bytes, so 1 padding byte follows
		chunk("fmt ", fmtBody(22050, 2)),
		chunk("data", samples),
		chunk("bext", []byte("metadata after the audio")),
	)

	wav, err := DecodeWAV(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("DecodeWAV: %v", err)
	}
	if wav.SampleRate != 22050 || wav.Channels != 2 || wav.BitsPerSample != 16 {
		t.Errorf("format = %d Hz, %d channels, %d-bit; want 22050 Hz, 2 channels, 16-bit",
			wav.SampleRate, wav.Channels, wav.BitsPerSample)
	}
	got, err := io.ReadAll(wav.Data)
	if err != nil {
		t.Fatalf("reading Data: %v", err)
	}
	if !bytes.Equal(got, samples) {
		t.Errorf("Data = %v, want %v", got, samples)
	}
}

// Every way a file can be broken or unsupported must produce an error, and
// the error must say which way.
func TestDecodeWAVRejects(t *testing.T) {
	fmt16 := chunk("fmt ", fmtBody(8000, 1))
	data := chunk("data", []byte{1, 0, 2, 0})
	eightBit := fmtBodyOf(fmtChunk{AudioFormat: 1, NumChannels: 1, SampleRate: 8000,
		ByteRate: 8000, BlockAlign: 1, BitsPerSample: 8})
	float := fmtBodyOf(fmtChunk{AudioFormat: 3, NumChannels: 1, SampleRate: 8000,
		ByteRate: 32000, BlockAlign: 4, BitsPerSample: 32})

	tests := []struct {
		name    string
		file    []byte
		wantErr string // part of the error message
	}{
		{"empty file", nil,
			"reading RIFF header: EOF"},
		// Each breaks one half of the check: RF64 has WAVE but not RIFF, and
		// the AVI has RIFF but not WAVE.
		{"RF64, the WAV for files over 4 GB", []byte("RF64\xff\xff\xff\xffWAVE"),
			"not a WAV file"},
		{"RIFF, but an AVI video", chunk("RIFF", []byte("AVI ")),
			"not a WAV file"},
		{"no data chunk", wavFile(fmt16),
			"(no data chunk?): EOF"},
		{"data before fmt", wavFile(data, fmt16),
			"data chunk before fmt chunk"},
		{"fmt chunk too small", wavFile(chunk("fmt ", make([]byte, 14)), data),
			"fmt chunk too small: 14 bytes"},
		{"cut off inside the fmt chunk", wavFile(append([]byte("fmt \x12\x00\x00\x00"), make([]byte, 10)...)),
			"reading fmt chunk: unexpected EOF"},
		{"8-bit samples", wavFile(chunk("fmt ", eightBit), data),
			"format 1, 8-bit"},
		{"32-bit float samples", wavFile(chunk("fmt ", float), data),
			"format 3, 32-bit"},
		// A LIST chunk claiming 1,000 bytes (e8 03 00 00) with only 3 after it.
		{"a chunk longer than the file", wavFile(fmt16, []byte("LIST\xe8\x03\x00\x00abc")),
			"skipping 1000 bytes: EOF"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := DecodeWAV(bytes.NewReader(tt.file))
			if err == nil {
				t.Fatalf("DecodeWAV succeeded; want an error containing %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q; want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

// stationHeader is how a station MP3's first frame begins:
//
//	ff fb  frame sync; MPEG-1 Layer III; no checksum
//	9      128 kbps
//	0      44.1 kHz; no padding byte in this frame
//	c4     mono
var stationHeader = []byte{0xff, 0xfb, 0x90, 0xc4}

// Whatever goes in, the same station format must come out.
func TestEncodeMP3(t *testing.T) {
	requireFFmpeg(t)

	tests := []struct {
		name       string
		sampleRate int
		channels   int
	}{
		{"stereo, like the Caruso file", 44100, 2},
		{"a lower sample rate", 22050, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// One second of a tone. Not silence: loudnorm can't handle pure
			// silence (see EncodeMP3).
			wav := WAV{
				SampleRate:    tt.sampleRate,
				Channels:      tt.channels,
				BitsPerSample: 16,
				Data:          bytes.NewReader(tone(tt.sampleRate, tt.channels, 1, 0.5)),
			}
			var mp3 bytes.Buffer
			if err := EncodeMP3(context.Background(), wav, &mp3); err != nil {
				t.Fatalf("EncodeMP3: %v", err)
			}

			if got := mp3.Bytes()[:min(4, mp3.Len())]; !bytes.Equal(got, stationHeader) {
				t.Errorf("MP3 starts % x; want % x", got, stationHeader)
			}
			// One second at 128 kbps is 16,000 bytes. The encoder pads the
			// start and end by a frame or two (418 bytes each), so allow for
			// that. (The ffmpeg this was written with gives 16,718.)
			if n := mp3.Len(); n < 16_000 || n > 17_000 {
				t.Errorf("one second encoded to %d bytes; want about 16,000", n)
			}
		})
	}
}

func TestEncodeMP3Refuses8Bit(t *testing.T) {
	// Refused before ffmpeg runs, so this needs no ffmpeg.
	wav := WAV{SampleRate: 8000, Channels: 1, BitsPerSample: 8, Data: bytes.NewReader(make([]byte, 8000))}
	if err := EncodeMP3(context.Background(), wav, io.Discard); err == nil {
		t.Error("EncodeMP3 accepted 8-bit audio; want an error")
	}
}

// Playout passes its context through, so a station shutting down must stop
// an encode. errors.Is can see context.Canceled inside our error because
// EncodeMP3 wraps it with %w.
func TestEncodeMP3Cancelled(t *testing.T) {
	requireFFmpeg(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled before we start

	wav := WAV{SampleRate: 44100, Channels: 1, BitsPerSample: 16, Data: bytes.NewReader(make([]byte, 88_200))}
	if err := EncodeMP3(ctx, wav, io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("EncodeMP3 with a cancelled context = %v; want context.Canceled", err)
	}
}

// Playout puts songs straight after the silence, so it must be whole
// station-format frames from its first byte to its last.
func TestSilence(t *testing.T) {
	requireFFmpeg(t)
	mp3, err := Silence(context.Background(), 250*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}

	// Walk it frame by frame. Each header's padding bit says whether its
	// frame is 417 or 418 bytes, so the next header must be exactly that far
	// on, and the last frame must end exactly at the end.
	var frames int
	for rest := mp3; len(rest) > 0; frames++ {
		if FirstFrame(rest) != 0 {
			t.Fatalf("frame %d: no station header at byte %d", frames, len(mp3)-len(rest))
		}
		size := 417
		if rest[2]&0x02 != 0 {
			size = 418
		}
		if size > len(rest) {
			t.Fatalf("frame %d is cut short: %d of its %d bytes", frames, len(rest), size)
		}
		rest = rest[size:]
	}

	// A frame is 1,152 samples, so 250 ms (11,025 samples) needs at least
	// 10. The encoder adds a little at each end, but not much more.
	t.Logf("250 ms of silence: %d frames, %d bytes", frames, len(mp3))
	if frames < 10 || frames > 14 {
		t.Errorf("%d frames; want 10 to 14", frames)
	}
}

func TestSilenceRejectsNoTime(t *testing.T) {
	// Refused before ffmpeg runs, so this needs no ffmpeg.
	if _, err := Silence(context.Background(), 0); err == nil {
		t.Error("Silence(0) succeeded; want an error")
	}
}

// tone makes seconds of a 440 Hz sine wave as 16-bit little-endian samples
// (each repeated for every channel), at amplitude: 0 is silent, 1 is full
// scale. Encoding tests use it instead of silence, which loudnorm can't
// handle (see EncodeMP3).
func tone(sampleRate, channels int, seconds, amplitude float64) []byte {
	n := int(seconds * float64(sampleRate))
	b := make([]byte, 0, n*channels*2)
	for i := range n {
		s := int16(amplitude * 32767 * math.Sin(2*math.Pi*440*float64(i)/float64(sampleRate)))
		for range channels {
			b = binary.LittleEndian.AppendUint16(b, uint16(s))
		}
	}
	return b
}

// requireFFmpeg skips the test when ffmpeg isn't installed: the encoder
// can't work without it, and that isn't a bug in our code.
func requireFFmpeg(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg isn't installed")
	}
}

// chunk builds one RIFF chunk: a 4-letter ID, the body's size as a
// little-endian uint32, the body, and a padding byte if the body's length is
// odd. The padding isn't counted in the size.
func chunk(id string, body []byte) []byte {
	var b bytes.Buffer
	b.WriteString(id)
	binary.Write(&b, binary.LittleEndian, uint32(len(body)))
	b.Write(body)
	if len(body)%2 == 1 {
		b.WriteByte(0)
	}
	return b.Bytes()
}

// wavFile builds a whole WAV. The file is itself one big chunk, "RIFF",
// whose body is "WAVE" followed by the other chunks.
func wavFile(chunks ...[]byte) []byte {
	body := []byte("WAVE")
	for _, c := range chunks {
		body = append(body, c...)
	}
	return chunk("RIFF", body)
}

// fmtBody is an 18-byte fmt chunk body for 16-bit PCM, like the one in the
// real file.
func fmtBody(sampleRate uint32, channels uint16) []byte {
	blockAlign := channels * 2
	return fmtBodyOf(fmtChunk{
		AudioFormat:   1,
		NumChannels:   channels,
		SampleRate:    sampleRate,
		ByteRate:      sampleRate * uint32(blockAlign),
		BlockAlign:    blockAlign,
		BitsPerSample: 16,
	})
}

// fmtBodyOf encodes any fmt chunk body, including the formats DecodeWAV must
// refuse: the usual 16 bytes, then a 2-byte extension size (0 here) that the
// decoder has to skip.
func fmtBodyOf(f fmtChunk) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, f)
	b.Write([]byte{0, 0})
	return b.Bytes()
}

func TestFirstFrame(t *testing.T) {
	junk := []byte{0x12, 0x34, 0x56}
	padded := []byte{0xff, 0xfb, 0x92, 0xc4} // a 418-byte frame's header
	tests := []struct {
		name string
		b    []byte
		want int
	}{
		{"header at the start", stationHeader, 0},
		{"padded header at the start", padded, 0},
		{"after junk, as mid-song", append(slices.Clone(junk), stationHeader...), 3},
		{"no header at all", junk, -1},
		{"empty", nil, -1},
		{"cut off before its last byte", stationHeader[:3], -1},
		// Other formats' headers, which the station never sends.
		{"160 kbps", []byte{0xff, 0xfb, 0xa0, 0xc4}, -1},
		{"stereo", []byte{0xff, 0xfb, 0x90, 0x64}, -1},
		{"48 kHz", []byte{0xff, 0xfb, 0x94, 0xc4}, -1},
		// A near miss must not hide a real header just after it.
		{"near miss, then a real one", []byte{0xff, 0xfb, 0xff, 0xfb, 0x90, 0xc4}, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FirstFrame(tt.b); got != tt.want {
				t.Errorf("FirstFrame(% x) = %d, want %d", tt.b, got, tt.want)
			}
		})
	}
}
