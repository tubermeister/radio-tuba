package radio

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"radio-tuba/internal/radio/audio"
	"radio-tuba/internal/radio/broadcaster"
	"radio-tuba/internal/radio/httpapi"
	"radio-tuba/internal/radio/library"
	"radio-tuba/internal/radio/nowplaying"
	"radio-tuba/internal/radio/playout"
	"radio-tuba/internal/radio/queue"
	"time"
)

const (
	// chunkSize is how many bytes playout publishes at a time: 4,096 bytes
	// is exactly 0.256 s at 16,000 bytes/s.
	chunkSize = 4096

	// listenerBuffer is how many chunks a listener may fall behind before
	// the broadcaster drops them: 64 chunks is about 16 seconds of audio.
	listenerBuffer = 64

	// historyChunks is the burst a new listener starts with, so their
	// player can begin almost at once: 12 chunks is about 3 seconds. It
	// costs 48 KB in all, not per listener, since everyone shares the same
	// chunks. It must be less than listenerBuffer.
	historyChunks = 12

	// silenceLength is how much silence plays at a time when no song is
	// ready: about one chunk's worth. (The encoder pads it to whole frames,
	// so it comes out at about 0.29 s.)
	silenceLength = 250 * time.Millisecond

	// DefaultMaxListeners is how many people can listen at once unless the
	// configuration says otherwise. Each uses about 133 kbps (the audio plus
	// TCP/IP headers), so 1,000 use about 133 Mbps: a quarter of a 500 Mbps
	// VPS port, leaving the rest for the blog, and for SSH when something
	// needs fixing.
	DefaultMaxListeners = 1000

	// This is the maximum size a voicenote upload can be, expressed in bytes. There is method to the madness here
	// Bytes per second = (sample rate X bit depth X channel count) / 8 (we have to divide by 8 to convert from bits to bytes)
	// if we put sensible defaults in here like 44,100 for the sample rate, a bit depth of 16 and mono channel we
	// get 88,200. Multiplied by 10 seconds which seems an appropriate max for a voicenote we get close to 900,000.
	// So a MB seems a sensible enough cap
	maxVoiceBytes = 1_000_000

	// Max duration of the voice note
	maxVoiceLength = 10*time.Second + 500*time.Millisecond
)

// Config is what Start needs to know.
type Config struct {
	// DataDir is the folder holding tracks.json and the WAVs it lists, and
	// an "art" folder of the record label photos it names.
	DataDir string

	// MaxListeners is how many people can listen at once. 0 means no limit.
	MaxListeners int

	Logger *slog.Logger
}

// we need a holder for both handlers so that main can differentiate between the two easier
type Handlers struct {
	Public http.Handler
	Voice  http.Handler // this should never be mounted publicly
}

// Start starts the station, which plays from now until ctx is cancelled,
// whether anyone is listening or not. It returns the handlers for the
// station's routes: /stream, /now-playing and /art/{name}.
//
// It returns an error if the station can't start: ffmpeg isn't installed,
// or the track list can't be read or has no songs in it.
func Start(ctx context.Context, cfg Config) (Handlers, error) {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default() // calling Info on a nil *slog.Logger panics
	}

	// Playout encodes every song with ffmpeg as it plays. Without ffmpeg it
	// would skip song after song forever, so refuse to start instead.
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return Handlers{}, fmt.Errorf("ffmpeg isn't installed: %w", err)
	}

	// Made once, and played whenever no song is ready, so listeners always
	// hear something. Short, because a song that becomes ready waits for the
	// silence playing to finish.
	silence, err := audio.Silence(ctx, silenceLength)
	if err != nil {
		return Handlers{}, fmt.Errorf("making silence: %w", err)
	}

	// hardcoded the tracks.json here
	tracks, err := library.Load(filepath.Join(cfg.DataDir, "tracks.json"), cfg.DataDir)
	if err != nil {
		return Handlers{}, fmt.Errorf("loading the track list: %w", err)
	}
	// With no songs, playout would stop the moment it started. Better to
	// find out now, while the program is starting.
	if len(tracks) == 0 {
		return Handlers{}, errors.New("the track list has no songs")
	}

	logger.Info("track list loaded", "songs", len(tracks))

	art := findArt(tracks, cfg.DataDir, logger)

	// build a new queue of songs, randomly shuffled at start
	q := queue.New(tracks, rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64())))

	// set up the listeners that take from playout first, so that playout can play without being blocked
	broadcast := broadcaster.New(listenerBuffer, historyChunks)
	go broadcast.Run(ctx)

	// setup what's on air for the board. Doesn't need a goroutine, just uses a simple mutex
	board := nowplaying.New()

	// setup the station. Use the methods we've built already with the receiver attached, so
	// playout can call them without knowing anything about them
	station := &playout.Playout{
		In:             q,
		Publish:        broadcast.Publish,
		Announce:       board.Set,
		Voice:          make(chan []byte, 1), // make a channel for the voice here
		BytesPerSecond: audio.Bitrate / 8,
		ChunkSize:      chunkSize,
		Silence:        silence,
		Logger:         logger,
	}
	go func() {
		// Run only returns at shutdown (context.Canceled) or when the queue
		// is empty, and the check above rules that out. So anything else is
		// unexpected: log it, and the blog carries on without the radio.
		if err := station.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			logger.Error("playout stopped", "error", err)
		}
	}()

	// setup the first server, the radio server.
	api := &httpapi.Server{
		Audio:        broadcast,
		NowPlaying:   board,
		Logger:       logger,
		MaxListeners: cfg.MaxListeners,
		Art:          art,
	}

	privateApi := &httpapi.VoiceServer{
		MaxBytes:    maxVoiceBytes,
		MaxDuration: maxVoiceLength,
		Say:         station.Say,
		Logger:      logger,
	}

	return Handlers{
		Public: api.Public(),
		Voice:  privateApi.Private(),
	}, nil
	// we return a struct here instead of two handlers so that main can differentiate between the two easier

}

func findArt(tracks []library.Song, dir string, logger *slog.Logger) map[string]string {
	// The label photos, by name, for the art route. A song whose photo is
	// missing plays on without one: a typo in tracks.json shouldn't stop the
	// station, but it should show up in the log.
	art := make(map[string]string)
	for i := range tracks {
		name := tracks[i].Art
		if name == "" {
			continue
		}
		path := filepath.Join(dir, "art", name)
		if _, err := os.Stat(path); err != nil {
			logger.Warn("label photo missing; the song will show without one", "song", tracks[i].Title, "error", err)
			tracks[i].Art = "" // so the page never asks for it
			continue
		}
		art[name] = path
	}
	return art
}
