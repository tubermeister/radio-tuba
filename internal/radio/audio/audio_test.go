package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

const testFileName = "../../../radio-data/originals/master-mbrsrs-mbrsjukebox-dlc_victor_1315_01_e2452_02-dlc_victor_1315_01_e2452_02.wav"

func TestDecodeWAV(t *testing.T) {
	f, err := os.Open(testFileName)
	if errors.Is(err, fs.ErrNotExist) {

		t.Skip("test WAV not found in radio-data/originals")
	}
	if err != nil {
		t.Fatalf("opening test file: %v", err)
	}
	defer f.Close()

	wav, err := DecodeWAV(f)
	if err != nil {
		t.Fatalf("DecodeWAV: %v", err)
	}
	t.Logf("%+v", wav)

	// The format, as macOS's afinfo reports it. Everything below depends on
	// it, so stop here if it's wrong.
	if wav.SampleRate != 44100 || wav.Channels != 1 || wav.BitsPerSample != 16 {
		t.Fatalf("format = %d Hz, %d channels, %d-bit; want 44100 Hz, 1 channel, 16-bit",
			wav.SampleRate, wav.Channels, wav.BitsPerSample)
	}

	// The data chunk holds 12,616,770 bytes: 6,308,385 samples of 2 bytes
	// each. Reading exactly that many fails if Data stops too early.
	samples := make([]int16, 6_308_385)
	if err := binary.Read(wav.Data, binary.LittleEndian, samples); err != nil {
		t.Fatalf("reading samples: %v", err)
	}

	// The near-silent lead-in groove at the very start.
	if got, want := samples[:7], []int16{0, 0, 0, -1, 0, 1, -1}; !slices.Equal(got, want) {
		t.Errorf("first samples = %v, want %v", got, want)
	}
	// One minute in: 60 × 44,100 = sample 2,646,000. The band is playing.
	if got, want := samples[2_646_000:2_646_008], []int16{246, 784, 36, 511, 385, -168, 1190, 233}; !slices.Equal(got, want) {
		t.Errorf("samples at 60 s = %v, want %v", got, want)
	}

	// Data must stop where the data chunk ends. The bext and iXML chunks
	// after it are metadata, and would be heard as noise.
	if n, _ := io.Copy(io.Discard, wav.Data); n != 0 {
		t.Errorf("Data had %d bytes after the last sample; metadata leaked into the audio", n)
	}
}

// The real file doesn't have every awkward case, so this builds one that
// does: an odd-sized chunk (so a padding byte follows it) before fmt, an
// 18-byte fmt chunk, and a chunk after data that mustn't be read as audio.
func TestDecodeWAVSkipsChunks(t *testing.T) {
	samples := []byte{1, 0, 2, 0, 3, 0} // three 16-bit samples: 1, 2, 3
	file := wavFile(
		chunk("LIST", []byte("odd")), // 3 bytes, so 1 padding byte follows
		chunk("fmt ", fmtBody(8000, 1)),
		chunk("data", samples),
		chunk("bext", []byte("metadata after the audio")),
	)

	wav, err := DecodeWAV(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("DecodeWAV: %v", err)
	}
	if wav.SampleRate != 8000 || wav.Channels != 1 || wav.BitsPerSample != 16 {
		t.Errorf("format = %d Hz, %d channels, %d-bit; want 8000 Hz, 1 channel, 16-bit",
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

// The rate and channel count must come through as the file states them.
// Each row of the table is one case; the loop below runs them all.
func TestDecodeWAVFormats(t *testing.T) {
	tests := []struct {
		name       string
		sampleRate uint32
		channels   uint16
	}{
		{"telephone-quality mono", 8000, 1},
		{"CD stereo, like the Caruso file", 44100, 2},
		{"studio mono", 48000, 1},
	}
	for _, tt := range tests {
		// t.Run makes each row its own subtest, reported by name, so one
		// failing row doesn't hide the others.
		t.Run(tt.name, func(t *testing.T) {
			file := wavFile(
				chunk("fmt ", fmtBody(tt.sampleRate, tt.channels)),
				chunk("data", make([]byte, 8)),
			)
			wav, err := DecodeWAV(bytes.NewReader(file))
			if err != nil {
				t.Fatalf("DecodeWAV: %v", err)
			}
			if wav.SampleRate != int(tt.sampleRate) || wav.Channels != int(tt.channels) || wav.BitsPerSample != 16 {
				t.Errorf("got %d Hz, %d channels, %d-bit; want %d Hz, %d channels, 16-bit",
					wav.SampleRate, wav.Channels, wav.BitsPerSample, tt.sampleRate, tt.channels)
			}
		})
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
		{"cut off inside the RIFF header", []byte("RIFF\x10\x00"),
			"reading RIFF header: unexpected EOF"},
		{"an MP3, not a WAV", append([]byte{0xff, 0xfb, 0x90, 0xc4}, make([]byte, 8)...),
			"not a WAV file"},
		{"RIFF, but an AVI video", chunk("RIFF", []byte("AVI ")),
			"not a WAV file"},
		{"no data chunk", wavFile(fmt16),
			"(no data chunk?): EOF"},
		{"cut off inside a chunk header", append(wavFile(fmt16), "da"...),
			"(no data chunk?): unexpected EOF"},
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
		{"already in station format", 44100, 1},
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

// loudnorm brings quiet and loud recordings to about the same loudness.
// These two tones go in 24 dB apart (one has 16 times the other's
// amplitude), and should come out within a couple of dB of each other.
func TestEncodeMP3EvensOutLoudness(t *testing.T) {
	requireFFmpeg(t)
	loudness := func(amplitude float64) float64 {
		t.Helper()
		wav := WAV{SampleRate: SampleRate, Channels: Channels, BitsPerSample: 16,
			Data: bytes.NewReader(tone(SampleRate, Channels, 6, amplitude))}
		var mp3 bytes.Buffer
		if err := EncodeMP3(context.Background(), wav, &mp3); err != nil {
			t.Fatal(err)
		}
		samples := decodeMP3(t, mp3.Bytes())
		// Only the second half: loudnorm takes a few seconds to settle.
		return rmsDB(samples[len(samples)/2:])
	}

	quiet, loud := loudness(0.03), loudness(0.48)
	t.Logf("in 24 dB apart; out: quiet tone %.1f dB, loud tone %.1f dB", quiet, loud)
	if diff := math.Abs(loud - quiet); diff > 2 {
		t.Errorf("tones came out %.1f dB apart; want within 2 dB", diff)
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

// decodeMP3 turns an MP3 back into 16-bit mono samples, with ffmpeg.
func decodeMP3(t *testing.T, mp3 []byte) []int16 {
	t.Helper()
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error",
		"-f", "mp3", "-i", "pipe:0", "-f", "s16le", "-ac", "1", "pipe:1")
	cmd.Stdin = bytes.NewReader(mp3)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("decoding the MP3: %v", err)
	}
	samples := make([]int16, len(out)/2)
	if err := binary.Read(bytes.NewReader(out), binary.LittleEndian, samples); err != nil {
		t.Fatal(err)
	}
	return samples
}

// rmsDB is how loud samples are on average (their root mean square), in
// decibels below full scale. 10·log10 of the mean square is the same as
// 20·log10 of its square root.
func rmsDB(samples []int16) float64 {
	var sum float64
	for _, s := range samples {
		f := float64(s) / 32768
		sum += f * f
	}
	return 10 * math.Log10(sum/float64(len(samples)))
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

// FirstFrame's header bytes are written out by hand, so check them against
// what EncodeMP3 really produces. If the format constants change, this fails.
func TestFirstFrameFindsEncodedFrames(t *testing.T) {
	requireFFmpeg(t)
	wav := WAV{SampleRate: SampleRate, Channels: Channels, BitsPerSample: 16,
		Data: bytes.NewReader(tone(SampleRate, Channels, 1, 0.5))}
	var buf bytes.Buffer
	if err := EncodeMP3(context.Background(), wav, &buf); err != nil {
		t.Fatal(err)
	}
	mp3 := buf.Bytes()

	if got := FirstFrame(mp3); got != 0 {
		t.Fatalf("FirstFrame on a fresh MP3 = %d, want 0", got)
	}
	// Start one byte in, like a listener joining mid-frame. The next header
	// is where the second frame starts: 417 or 418 bytes in.
	if got := FirstFrame(mp3[1:]) + 1; got != 417 && got != 418 {
		t.Errorf("second frame found at byte %d, want 417 or 418", got)
	}
}
