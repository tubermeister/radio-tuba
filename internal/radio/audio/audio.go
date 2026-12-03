// Package audio handles the station's sound. It reads WAV recordings and
// encodes them into the station's MP3 format. Playout calls it for every song
// at play time, so the WAVs on disk are the only copy of the music.

package audio

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// The station format, what every listener receives.
const (
	// Bitrate is in bits per second. It's constant (CBR), so playout can pace
	// the stream at Bitrate/8 bytes per second.
	Bitrate    = 128_000
	SampleRate = 44_100
	Channels   = 1 // 1920s records are mono mostly
	loudnorm   = "loudnorm=I=-16:TP=-1.5:LRA=11"
)

// loudnorm is the ffmpeg filter that brings every song to the same 'loudness'.
// loudness is measured in LUFS (loudness units relative to full scale). I've
// just chosen some values that seem to work fine.
// I = integrated loudness, -16 seems standard for streams
// Tp = true peak, how loud the loudest moment can be. In dBTP.
// LRA = loudness range, in LU, how much the loud and quiet passages can differ.

// It runs in one pass, as the song is encoded, adjusting the gain as it goes
// with a few seconds' lookahead. Measuring each song first and then applying
// one fixed gain (two passes) is more faithful but hey ho

// The first 12 bytes of every WAV file.
type riffHeader struct {
	ID     [4]byte // "RIFF"
	Size   uint32  // size of everything after this field
	Format [4]byte // "WAVE"
}

type fmtChunk struct {
	AudioFormat   uint16 // 1 = integer PCM
	NumChannels   uint16
	SampleRate    uint32
	ByteRate      uint32 // SampleRate * NumChannels * BitsPerSample/8
	BlockAlign    uint16 // NumChannels * BitsPerSample/8
	BitsPerSample uint16
}

type chunkHeader struct {
	ID   [4]byte // "fmt ", "data", "JUNK"… ([4]byte, not string: a string has no fixed size)
	Size uint32
}

// we only need the important bits from the wav, so can discard the rest
type WAV struct {
	SampleRate    int
	Channels      int
	BitsPerSample int
	Data          io.Reader // the samples, ending at the end of the "data" chunk
}

// Duration is how long n bytes of w's samples play for: n divided by the
// bytes in each second (samples a second, times channels, times bytes a
// sample). A WAV's sizes are 32-bit, so n*time.Second can't overflow.
func (w WAV) Duration(n int) time.Duration {
	bytesPerSecond := w.SampleRate * w.Channels * w.BitsPerSample / 8
	return time.Duration(n) * time.Second / time.Duration(bytesPerSecond)
}

// DecodeWAV reads a WAV's headers and returns its format, with data positioned
// at the first sample. Only 16-bit integer PCM is supported so ingestion will have to stick to that
func DecodeWAV(r io.Reader) (WAV, error) {

	// gonna do a lot of reads so fewer system calls if we read from memory
	br := bufio.NewReader(r)

	// whole file is one RIFF chunk whose body starts with WAVE
	// every number is little-endian
	// ids are plain text so byte order not affected
	var riff riffHeader
	if err := binary.Read(br, binary.LittleEndian, &riff); err != nil {
		return WAV{}, fmt.Errorf("error reading RIFF header: %w", err)
	}
	if string(riff.ID[:]) != "RIFF" || string(riff.Format[:]) != "WAVE" {
		return WAV{}, errors.New("not a WAV file")
	}

	// here we walk the chunks, read 8 bytes then use or skip. Each header has the size
	var format *fmtChunk
	for {

		var header chunkHeader
		if err := binary.Read(br, binary.LittleEndian, &header); err != nil {
			// running out of file here means there was no data chunk
			return WAV{}, fmt.Errorf("reading chunk header (no data chunk?): %w", err)
		}

		switch string(header.ID[:]) {
		case "fmt ": // IDs are always 4 bytes, so this one ends in a space
			if header.Size < 16 {
				return WAV{}, fmt.Errorf("fmt chunk too small: %d bytes", header.Size)
			}
			var f fmtChunk
			if err := binary.Read(br, binary.LittleEndian, &f); err != nil {
				return WAV{}, fmt.Errorf("reading fmt chunk: %w", err)
			}
			// the chunk can be longer than our 16-byte struct so in this case we skip
			if err := skipChunk(br, header.Size-16); err != nil {
				return WAV{}, err
			}
			format = &f

		case "data":
			// theoretically at this point we should know the format
			if format == nil {
				return WAV{}, errors.New("data chunk before fmt chunk")
			}
			// everything downstream treats samples as 16-bit integers so best
			// to refuse here rather than turn it into noise

			if format.AudioFormat != 1 || format.BitsPerSample != 16 {
				return WAV{}, fmt.Errorf("unsupported audio: format %d, %d-bit (only 16-bit integer PCM)",
					format.AudioFormat, format.BitsPerSample)
			}
			// without these there's nothing to play, and Duration would
			// divide by zero
			if format.SampleRate == 0 || format.NumChannels == 0 {
				return WAV{}, fmt.Errorf("unsupported audio: %d Hz, %d channels", format.SampleRate, format.NumChannels)
			}
			return WAV{
				SampleRate:    int(format.SampleRate),
				Channels:      int(format.NumChannels),
				BitsPerSample: int(format.BitsPerSample),
				// sometimes there is more metadata we don't care about after
				// the actual song. just get rid of them.

				Data: io.LimitReader(br, int64(header.Size)),
			}, nil

		default:
			// a chunk we don't need (JUNK, LIST, bext etc. ). Its size says how
			// far to jump to reach the next header.
			if err := skipChunk(br, header.Size); err != nil {
				return WAV{}, err
			}
		}
	}
}

// skipChunk discards n bytes of a chunk's body, plus the padding byte RIFF
// adds after an odd-sized body (n&1 is 1 when n is odd). Discard reuses the
// reader's buffer, so a corrupt size can't make us allocate lots of memory.
func skipChunk(br *bufio.Reader, n uint32) error {
	// convert to avoid integer overflow
	total := int(n) + int(n&1)
	if _, err := br.Discard(total); err != nil {
		return fmt.Errorf("skipping %d bytes: %w", total, err)
	}
	return nil
}

// EncodeMP3 pipes wav's samples through ffmpeg and writes a station-format
// MP3 to w, at the station's loudness. It reads wav.Data to the end, so a
// WAV can only be encoded once.

// A WAV that's nothing but digital silence (every sample 0) fails: loudnorm
// can't measure its loudness, which is minus infinity, so it outputs NaN
// instead of samples, and ffmpeg's MP3 encoder aborts. Silence in part of a
// song is fine.
// made this its own function so nothing apart from silence can request that
// loudnorm be turned off
func EncodeMP3(ctx context.Context, wav WAV, w io.Writer) error {
	return encodeMP3(ctx, wav, w, true)
}

// encodeMP3 is EncodeMP3, with the loudness normalising optional. Only
// Silence turns it off.
func encodeMP3(ctx context.Context, wav WAV, w io.Writer, normalise bool) error {
	// ffmpeg is told below that the samples are 16-bit. Anything else would be
	// misread as noise, so it is refused here
	if wav.BitsPerSample != 16 {
		return fmt.Errorf("can't encode %d-bit audio, only 16-bit", wav.BitsPerSample)
	}

	// raw samples have no header, so these flags are the only way ffmpeg knows how
	// to read them
	input := []string{
		"-f", "s16le", // this means signed 16-bit little-endian
		"-ar", strconv.Itoa(wav.SampleRate), // wav's own rate
		"-ac", strconv.Itoa(wav.Channels), // wav's own channel count
		"-i", "pipe:0",
	}

	args := []string{"-hide_banner", "-loglevel", "error"} // only print real errors
	args = append(args, input...)
	// output, everything after -i. First, if asked, the same loudness for
	// every song. loudnorm works at 192 kHz inside, and the -ar below
	// converts back
	if normalise {
		args = append(args, "-af", loudnorm)
	}
	args = append(args,
		// then constant-bitrate MP3 in the station format, on stdout (pipe 1)
		// ffmpeg converts from the input's rate and channels to these.
		"-ar", strconv.Itoa(SampleRate),
		"-ac", strconv.Itoa(Channels),
		"-c:a", "libmp3lame",
		"-b:a", strconv.Itoa(Bitrate),
		// no ID3 tags or Info frame, which would end up mid-stream when tracks
		// are played back to back.
		"-map_metadata", "-1",
		"-id3v2_version", "0",
		"-write_id3v1", "0",
		"-write_xing", "0",
		"-f", "mp3",
		"pipe:1",
	)

	//  put arguments in as a slice, not exactly user input but better safe than sorry
	// CommandContext kills ffmpeg if ctx is cancelled (the station shutting down, say)
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.Stdin = wav.Data // the samples go in
	cmd.Stdout = w       // the MP3 comes out
	// ffmpeg explains failures on stderr which is kept for the error message.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	// run starts ffmpeg and waits for it to finish. It's clever enough to copy stdin and
	// stdout in separate goroutines, so neither pipe can fill up while the
	// other waits, which would deadlock
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(stderr.String()))
	}

	return nil
}

// we need something to play in the following cases:
//   - the encoding takes longer than expected
//   - lots of songs fail in a row
//   - at startup when there's nothing yet encoded
//     This function returns about d of silence as MP3 in the stations format.
//
// The encoder pads it out to whole frames so it comes out a little longer, if you're timing.
func Silence(ctx context.Context, d time.Duration) ([]byte, error) {
	// integer maths, so 250 ms is exactly 11,025 samples
	samples := int(int64(d) * SampleRate / int64(time.Second))
	if samples <= 0 {
		return nil, fmt.Errorf("silence must last at least one sample, not %v", d)
	}
	wav := WAV{
		SampleRate:    SampleRate,
		Channels:      Channels,
		BitsPerSample: 16,
		// in signed 16-bit samples, 0 is the speaker at rest and make fills
		// a new slice with zeros
		// two bytes per sample.
		Data: bytes.NewReader(make([]byte, samples*Channels*2)),
	}
	var mp3 bytes.Buffer
	// not normalised as silence is silent at any volume
	if err := encodeMP3(ctx, wav, &mp3, false); err != nil {
		return nil, fmt.Errorf("encoding silence: %w", err)
	}
	return mp3.Bytes(), nil
}

// This is necessary for a few reasons. Downstream, the stream is cut up without regards to frames.
// Playout is cutting songs up into 4096 byte chunks. Mp3 as a format is a run of frames, each of 417 or 418
// bytes plus a little 4 byte header. Mostly the chunk boundaries don't align with the frames, so most chunks
// begin part way through a frame. A new listener starts on one of those chunks, they get a burst of the last
// 12 chunks. Chome and other browsers don't realise it's an mp3 stream if it doesn't start bang on a frame (i.e.
// the mp3 header). This introduced lag whilst the browser waited to identify the stream as mp3.
// This function returns the index of the first mp3 frame header in b, or -1 if there isn't one.
// It only recognises headers in the station's own format, byte by byte:
//
//	ff fb  sync word: MPEG-1, Layer III, no CRC
//	90/92  128 kbps (Bitrate), 44.1 kHz (SampleRate); 0x02 is the padding
//	       bit, set on the 418-byte frames and clear on the 417-byte ones
//	c4     mono (Channels)
func FirstFrame(b []byte) int {
	for i := 0; i+4 <= len(b); i++ {
		// &^ is AND NOT: it clears the padding bit, so 0x90 and 0x92 both
		// compare equal to 0x90.
		// looking for [0xff, 0xfb, 0x90 or 0x92, 0xc4]
		if b[i] == 0xff && b[i+1] == 0xfb && b[i+2]&^0x02 == 0x90 && b[i+3] == 0xc4 {
			return i
		}
	}
	return -1
}
