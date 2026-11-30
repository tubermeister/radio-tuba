package playout

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"radio-tuba/internal/radio/audio"
	"radio-tuba/internal/radio/library"
	"radio-tuba/internal/radio/queue"
	"time"
)

// playout is the key part of the station and the clock. It reads bytes from files and releases them at real-time
// speed. It will keep going even if there are no listeners

// we need a max lag such that it doesn't fall behind real time too much
const maxLag = 2 * time.Second

type NowPlaying struct {
	Song    library.Song
	Started time.Time `json:"started"`
}

// playout needs a collection of file names representing the songs coming in, and it needs somewhere
// to put what it spits out. Publish is where the music goes, and it sends metadata on the current
// song to the browser. But it doesn't need to know where its output is going
type Playout struct {
	In       *queue.Queue
	Voice    chan []byte
	Publish  func(chunk []byte)
	Announce func(np NowPlaying)

	BytesPerSecond int // mp3 requires 16,000
	ChunkSize      int // doesn't matter too much, something reasonable like 4096 is fine

	// Silence plays whenever no song is ready, so listeners always have
	// something to hear: at startup while the first song encodes, or while
	// songs keep failing. It must be one complete station-format MP3, like
	// audio.Silence makes, and it's always played whole.
	Silence []byte

	Logger *slog.Logger
}

// prepared is a song that has been encoded and is ready to play.
type prepared struct {
	song library.Song
	mp3  []byte
}

// this gets bytes straight from the voice handler, which handles the /voice http request and
// gives them to playout's voice channel
func (p *Playout) Say(mp3 []byte) bool {

	select {
	case p.Voice <- mp3:
		return true
	default:
		return false
	}
}

// Run plays songs from the queue, one after another, until ctx is cancelled.
// A song that can't be opened or encoded is skipped. Only an empty queue or
// a shutdown makes Run return.
//
// Songs are encoded one ahead, by a goroutine of their own, so the next one
// is ready the moment the current one ends. If it isn't (at startup, say),
// Silence plays until it is.
func (p *Playout) Run(ctx context.Context) error {
	// Checked up front, because each would go wrong later in a confusing way:
	// a zero BytesPerSecond makes the pacer divide by zero, a zero ChunkSize
	// means a song never gets any shorter, and a nil Publish panics on the
	// first chunk.
	if p.BytesPerSecond <= 0 || p.ChunkSize <= 0 {
		return errors.New("playout: BytesPerSecond and ChunkSize must both be set")
	}
	if p.Publish == nil {
		return errors.New("playout: Publish must be set")
	}
	if p.Logger == nil {
		p.Logger = slog.Default() // calling Error on a nil *slog.Logger panics
	}

	// One clock for the whole station, not one per song. Any delay, such as
	// the first song's encoding, is caught up like any other.
	clock := &pacer{
		bytesPerSecond: int64(p.BytesPerSecond),
		start:          time.Now()}

	// The encoder gets a context of its own, so Run can stop it whenever Run
	// stops, for whatever reason. (This ctx hides the one passed in; from
	// here on, everything should use this one.)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Unbuffered: the encoder finishes the next song, then waits holding it
	// until this one ends. So at most two songs are in memory, the one
	// playing and the one waiting.
	ready := make(chan prepared)
	// Buffered, so the encoder can always hand over its error and exit, even
	// if nobody is reading yet.
	encoderErr := make(chan error, 1)
	go func() {
		encoderErr <- p.encodeAhead(ctx, ready)
	}()

	// stopEncoder stops the encoder and waits for it, so no ffmpeg is still
	// running after Run has returned.
	stopEncoder := func(err error) error {
		cancel()
		<-encoderErr
		return err
	}

	for {
		select {
		// if there's a voice note waiting
		case voicenote := <-p.Voice:
			if p.Announce != nil {
				p.Logger.Info("now playing a note from the host")

				p.Announce(NowPlaying{Song: library.Song{Title: "A note from the host", Performer: "B. Tuba"}, Started: time.Now()})
			}
			// we can play voicenotes the same way we'd play regular songs
			err := p.playCurrentSong(ctx, voicenote, clock)
			if err != nil {
				return stopEncoder(err)
			}

		default:
			// if not we can skip
		}

		// Playing silence and playing a song only fail when ctx is
		// cancelled, so every error below means the station is shutting
		// down.
		next, ok, err := p.nextSong(ctx, ready, clock)
		if err != nil {
			return stopEncoder(err)
		}
		if !ok {
			// The encoder closes ready when it stops: the queue was empty, or
			// the station is shutting down. Its error says which.
			return <-encoderErr
		}

		p.Logger.Info("now playing", "title", next.song.Title, "performer", next.song.Performer)
		// Announce is optional: main doesn't have to want to know.
		if p.Announce != nil {
			p.Announce(NowPlaying{Song: next.song, Started: time.Now()})
		}

		err = p.playCurrentSong(ctx, next.mp3, clock)
		if err != nil {
			return stopEncoder(err)
		}
	}
}

// nextSong waits for the encoder's next song, playing Silence until it's
// ready. ok is false once the encoder has stopped and closed ready. The
// error is only ever ctx's, from a shutdown during the silence.
//
// ready is receive-only here (<-chan): nextSong can take songs from it, but
// the compiler won't let it send on it or close it. Only the encoder may.
func (p *Playout) nextSong(ctx context.Context, ready <-chan prepared, clock *pacer) (prepared, bool, error) {
	// With no silence to play, all we can do is wait. Without this, the loop
	// below would play nothing, wait for nothing, and spin as fast as the
	// CPU allows.
	if len(p.Silence) == 0 {
		next, ok := <-ready
		return next, ok, nil
	}

	for {
		select {
		case next, ok := <-ready:
			return next, ok, nil
		default:
			// No song yet: play the silence, then look again. It goes
			// through the same pacer as the songs, which holds each chunk
			// until it's due, so this goes round about four times a second,
			// not millions. playCurrentSong doesn't care that it isn't a
			// song: it just paces bytes.
			if err := p.playCurrentSong(ctx, p.Silence, clock); err != nil {
				return prepared{}, false, err
			}
		}
	}
}

// encodeAhead takes songs from the queue, encodes them, and hands each one
// to Run through ready. It's the only caller of p.In.Next. It closes ready
// when it stops, which is only when the queue is empty or ctx is cancelled.
func (p *Playout) encodeAhead(ctx context.Context, ready chan<- prepared) error {
	// Only the sender closes a channel: the same rule as the broadcaster.
	defer close(ready)

	for {
		song, ok := p.In.Next()
		if !ok {
			return errors.New("playout: the queue has no songs")
		}

		mp3, err := p.encode(ctx, song)
		if err != nil {
			// ffmpeg is killed when ctx is cancelled, so this "failure" may
			// just mean we're shutting down.
			if ctx.Err() != nil {
				return ctx.Err()
			}
			p.Logger.Error("can't play song, skipping it", "title", song.Title, "error", err)

			// Wait a second before trying the next song. Normally the
			// encoder spends most of its time waiting for Run to take the
			// last song it encoded, but if every file were broken it would
			// never wait, and would spin as fast as the CPU allows.
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
				return ctx.Err()
			}
			continue
		}

		// The handover. Once sent, the MP3 belongs to Run, and this
		// goroutine never touches it again.
		select {
		case ready <- prepared{song: song, mp3: mp3}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// encode turns one song's WAV into a complete MP3 in memory. The whole song
// is encoded before any of it plays, so a failure never airs half a song.
func (p *Playout) encode(ctx context.Context, song library.Song) ([]byte, error) {
	f, err := os.Open(song.FileName)
	if err != nil {
		return nil, err
	}
	// defer runs when encode returns, so each file is closed as soon as its
	// song is encoded. In Run's loop it would wait until the station stopped.
	defer f.Close()

	wav, err := audio.DecodeWAV(f)
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	if err := audio.EncodeMP3(ctx, wav, &buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// playCurrentSong hands mp3 to Publish one chunk at a time, each at the
// moment the clock says it's due. It returns nil once the whole song has
// been sent, or ctx's error if the station is shutting down.
func (p *Playout) playCurrentSong(ctx context.Context, mp3 []byte, clock *pacer) error {
	for len(mp3) > 0 {
		// The last chunk is usually shorter: send only what's left.
		n := min(p.ChunkSize, len(mp3))
		// A view into the song, not a copy: nothing writes to mp3 after
		// encoding, so every listener can share it. The third index caps
		// the chunk's capacity at n, so an append to it can't write over
		// the next chunk.
		chunk := mp3[:n:n]
		mp3 = mp3[n:]

		if err := clock.wait(ctx); err != nil {
			return err
		}
		p.Publish(chunk)
		// Counted after sending, because wait works out when the next
		// chunk is due from the bytes already sent.
		clock.sent += int64(n)
	}
	return nil
}

// when is byte n due? with 4096 bytes every 256ms, we need to keep track of the milliseconds
type pacer struct {
	bytesPerSecond int64     // 16,000
	start          time.Time // when the clock started
	sent           int64     // bytes sent since start
}

// this is the wait function, playout will call this, then send the chunk, then add the bytes
// to sent. just blocks until we need to deliver the next chunk
func (p *pacer) wait(ctx context.Context) error {
	// when the next chunk will be due
	due := p.start.Add(bytesToDuration(p.sent, p.bytesPerSecond))
	// checks if the due date has elapsed
	late := time.Since(due)
	if late > maxLag {
		p.start, p.sent = time.Now(), 0
		return nil // reset and go again
	}
	if late >= 0 {
		return nil // if it's late at all just go now
	}
	// if not we can proceed, and send a signal on timer to go off when it should
	// use a timer so ctx can interrupt it as opposed to sleep
	timer := time.NewTimer(-late)
	defer timer.Stop()
	select {
	case <-timer.C:
		// when we get the signal we can return
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// bytesToDuration is how long n bytes take to play, given a bytes per second
// we need a function here as we're using nanoseconds stored in an int64 which can
// overflow given 7 or so days on air. This just uses integers so the multiplication stays
// small
func bytesToDuration(n, bytesPerSecond int64) time.Duration {
	whole := n / bytesPerSecond
	rest := n % bytesPerSecond
	return time.Duration(whole)*time.Second + time.Duration(rest)*time.Second/time.Duration(bytesPerSecond)
}
