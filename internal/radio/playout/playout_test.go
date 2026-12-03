package playout

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"radio-tuba/internal/radio/library"
	"radio-tuba/internal/radio/queue"
)

var quiet = slog.New(slog.DiscardHandler)

func requireFFmpeg(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg isn't installed")
	}
}

// testSongs writes n WAVs of a quiet tone, each lasting seconds, and returns
// them as songs titled "song 1", "song 2" and so on. A tone, not silence:
// the encoder can't loudness-normalise pure silence (see audio.EncodeMP3).
func testSongs(t *testing.T, n, seconds int) []library.Song {
	t.Helper()
	const rate, channels, bits = 44100, 1, 16
	dataSize := seconds * rate * channels * bits / 8

	le := binary.LittleEndian
	wav := []byte("RIFF")
	wav = le.AppendUint32(wav, uint32(36+dataSize))
	wav = append(wav, "WAVEfmt "...)
	wav = le.AppendUint32(wav, 16) // fmt chunk size
	wav = le.AppendUint16(wav, 1)  // PCM
	wav = le.AppendUint16(wav, channels)
	wav = le.AppendUint32(wav, rate)
	wav = le.AppendUint32(wav, rate*channels*bits/8) // bytes per second
	wav = le.AppendUint16(wav, channels*bits/8)      // bytes per sample
	wav = le.AppendUint16(wav, bits)
	wav = append(wav, "data"...)
	wav = le.AppendUint32(wav, uint32(dataSize))
	// A 440 Hz sine wave, at about a tenth of full scale.
	for i := range seconds * rate {
		s := int16(3000 * math.Sin(2*math.Pi*440*float64(i)/rate))
		wav = le.AppendUint16(wav, uint16(s))
	}

	dir := t.TempDir()
	var songs []library.Song
	for i := range n {
		path := filepath.Join(dir, fmt.Sprintf("song%d.wav", i+1))
		if err := os.WriteFile(path, wav, 0o644); err != nil {
			t.Fatal(err)
		}
		songs = append(songs, library.Song{Title: fmt.Sprintf("song %d", i+1), Path: path})
	}
	return songs
}

func newQueue(songs []library.Song) *queue.Queue {
	return queue.New(songs, rand.New(rand.NewPCG(1, 1)))
}

func TestRunChecksSettings(t *testing.T) {
	publish := func([]byte) {}

	tests := []struct {
		name string
		p    *Playout
	}{
		{"no BytesPerSecond", &Playout{ChunkSize: 4096, Publish: publish}},
		{"no ChunkSize", &Playout{BytesPerSecond: 16000, Publish: publish}},
		{"no Publish", &Playout{BytesPerSecond: 16000, ChunkSize: 4096}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.p.Run(context.Background()); err == nil {
				t.Error("Run started anyway")
			}
		})
	}
}

// A Playout made without a constructor takes voice notes, one waiting at a
// time, even when two arrive at once from different goroutines.
func TestSayHoldsOneNote(t *testing.T) {
	p := &Playout{}
	var wg sync.WaitGroup
	var accepted atomic.Int32
	for range 2 {
		wg.Go(func() {
			if p.Say([]byte("note")) {
				accepted.Add(1)
			}
		})
	}
	wg.Wait()
	if got := accepted.Load(); got != 1 {
		t.Errorf("%d voice notes accepted, want 1", got)
	}
}

// A note handed to Say plays before the next song, announced as being from
// the host, and once it has played, Say takes the next one.
func TestRunPlaysVoiceNote(t *testing.T) {
	var announced []string
	var played []byte
	p := &Playout{
		Queue:          newQueue(nil), // no songs: Run stops once the note has played
		BytesPerSecond: 1_000_000,
		ChunkSize:      4096,
		Logger:         quiet,
		Publish:        func(chunk []byte) { played = append(played, chunk...) },
		Announce:       func(np NowPlaying) { announced = append(announced, np.Song.Title) },
	}
	if !p.Say([]byte("hello")) {
		t.Fatal("Say refused the first note")
	}
	if err := p.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "no songs") {
		t.Fatalf("Run = %v; want the no-songs error", err)
	}
	if string(played) != "hello" || len(announced) != 1 || announced[0] != "A note from the host" {
		t.Errorf("played %q, announced %q; want the note, announced once as from the host", played, announced)
	}
	if !p.Say([]byte("again")) {
		t.Error("Say refused a note after the first had played")
	}
}

// The encoder's error has to reach Run through the channel, and Run must
// return it instead of waiting forever for a song that will never come.
func TestRunStopsOnEmptyQueue(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p := &Playout{Queue: newQueue(nil), BytesPerSecond: 16000, ChunkSize: 4096, Publish: func([]byte) {}}

	err := p.Run(ctx)
	if err == nil || !strings.Contains(err.Error(), "no songs") {
		t.Fatalf("Run = %v; want the encoder's no-songs error", err)
	}
}

// The point of encoding ahead: when one song ends, the next is already
// encoded, so it starts at once instead of after an encode.
func TestRunHasNoGapBetweenSongs(t *testing.T) {
	requireFFmpeg(t)
	songs := testSongs(t, 2, 30)

	// How long one encode takes on this machine. Without encoding ahead,
	// that's how long the station would go quiet between songs.
	began := time.Now()
	mp3, err := (&Playout{}).encode(context.Background(), songs[0])
	if err != nil {
		t.Fatal(err)
	}
	encodeTime := time.Since(began)

	// Play fast, to keep the test short, but each song must still take
	// longer to play than the next takes to encode, or no design could
	// avoid a gap.
	playTime := max(time.Second, 3*encodeTime)
	bps := int(time.Duration(len(mp3)) * time.Second / playTime)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var titles []string
	var lastOfFirst, firstOfSecond time.Time
	p := &Playout{
		Queue:          newQueue(songs),
		BytesPerSecond: bps,
		ChunkSize:      4096,
		Logger:         quiet,
		// Publish and Announce are called from Run, which runs in this
		// test's goroutine, so these variables need no locking.
		Publish: func([]byte) {
			switch len(titles) {
			case 1:
				lastOfFirst = time.Now()
			case 2:
				if firstOfSecond.IsZero() {
					firstOfSecond = time.Now()
				}
			}
		},
		Announce: func(np NowPlaying) {
			titles = append(titles, np.Song.Title)
			if len(titles) == 3 {
				cancel()
			}
		},
	}
	if err := p.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v; want context.Canceled", err)
	}

	gap := firstOfSecond.Sub(lastOfFirst)
	t.Logf("one encode takes %v; the gap between songs was %v",
		encodeTime.Round(time.Millisecond), gap.Round(time.Millisecond))
	if gap > encodeTime/2 {
		t.Errorf("gap between songs was %v; encoding ahead should make it far shorter than one encode (%v)", gap, encodeTime)
	}
	if titles[0] == titles[1] || titles[1] == titles[2] {
		t.Errorf("played %q: a song repeated back to back", titles)
	}
}

// A broken song is skipped by the encoder, so Run never announces it, and
// the station carries on with the songs that work.
func TestRunSkipsBrokenSongs(t *testing.T) {
	requireFFmpeg(t)
	good := testSongs(t, 1, 2)[0]
	broken := library.Song{Title: "missing", Path: filepath.Join(t.TempDir(), "missing.wav")}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var titles []string
	p := &Playout{
		Queue:          newQueue([]library.Song{good, broken}),
		BytesPerSecond: 1_000_000,
		ChunkSize:      4096,
		Logger:         quiet,
		Publish:        func([]byte) {},
		Announce: func(np NowPlaying) {
			titles = append(titles, np.Song.Title)
			// The queue alternates the two songs, so a second announcement
			// means the broken one came up in between and was skipped.
			if len(titles) == 2 {
				cancel()
			}
		},
	}
	if err := p.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v; want context.Canceled", err)
	}
	for _, title := range titles {
		if title != good.Title {
			t.Errorf("announced %q; broken songs should be skipped", title)
		}
	}
}

// While no song can be played, the station plays silence instead, at the
// same pace as music. Here the only song is missing, so the encoder never
// has one to hand over (and no ffmpeg is needed).
func TestRunPlaysSilenceWhileSongsFail(t *testing.T) {
	missing := library.Song{Title: "missing", Path: filepath.Join(t.TempDir(), "missing.wav")}
	// Any bytes will do: playout never looks inside them. 1,600 bytes at
	// 16,000 bytes a second is a tenth of a second.
	silence := bytes.Repeat([]byte("."), 1600)
	const clips = 5

	// The timeout fails the test if no silence ever plays, instead of
	// hanging it.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var played [][]byte
	var lastPlayed time.Time
	p := &Playout{
		Queue:          newQueue([]library.Song{missing}),
		BytesPerSecond: 16000,
		ChunkSize:      4096,
		Silence:        silence,
		Logger:         quiet,
		Publish: func(chunk []byte) {
			played = append(played, chunk)
			if len(played) == clips {
				lastPlayed = time.Now()
				cancel()
			}
		},
		Announce: func(np NowPlaying) {
			t.Errorf("announced %q, but no song can be played", np.Song.Title)
		},
	}
	began := time.Now()
	if err := p.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v; want context.Canceled", err)
	}

	for i, chunk := range played[:clips] {
		if !bytes.Equal(chunk, silence) {
			t.Errorf("chunk %d is %d bytes of something else; want the silence", i, len(chunk))
		}
	}
	// The first clip plays at once, and each one after it a tenth of a
	// second later. Any faster would mean the silence isn't paced, and it
	// would flood every listener's mailbox.
	want := (clips - 1) * 100 * time.Millisecond
	if took := lastPlayed.Sub(began); took < want {
		t.Errorf("%d clips took %v; paced, they take at least %v", clips, took, want)
	}
}

// Silence gives way to a song as soon as one is ready, and never interrupts
// it: the whole song plays, byte for byte, straight after the silence.
func TestRunPlaysSilenceUntilASongIsReady(t *testing.T) {
	requireFFmpeg(t)
	songs := testSongs(t, 2, 1)
	// The two WAVs are identical, so whichever plays first encodes to this.
	want, err := (&Playout{}).encode(context.Background(), songs[0])
	if err != nil {
		t.Fatal(err)
	}
	// Not an MP3, so it can't be mistaken for part of the song.
	silence := bytes.Repeat([]byte("."), 1600)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var silences int
	var announced bool
	var song []byte // everything published after the first announcement
	p := &Playout{
		Queue:          newQueue(songs),
		BytesPerSecond: 160_000, // ten times real speed, to keep the test short
		ChunkSize:      4096,
		Silence:        silence,
		Logger:         quiet,
		Publish: func(chunk []byte) {
			if !announced {
				if !bytes.Equal(chunk, silence) {
					t.Errorf("before the first song: %d bytes of something else; want only silence", len(chunk))
				}
				silences++
				return
			}
			song = append(song, chunk...)
			if len(song) >= len(want) {
				cancel()
			}
		},
		Announce: func(NowPlaying) { announced = true },
	}
	if err := p.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v; want context.Canceled", err)
	}

	// Starting ffmpeg takes far longer than Run takes to reach its first
	// select, so some silence always plays first.
	t.Logf("%d silences before the first song", silences)
	if silences == 0 {
		t.Error("no silence before the first song; want some while it encodes")
	}
	if !bytes.Equal(song[:len(want)], want) {
		t.Error("the first song didn't play whole and unbroken straight after the silence")
	}
}
