package httpapi

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"radio-tuba/internal/radio/audio"
)

type Voice struct {
	MaxBytes    int
	MaxDuration time.Duration
	Logger      *slog.Logger
	Say         func(mp3 []byte) bool
}

func (v *Voice) Handler() http.Handler {
	if v.Logger == nil {
		v.Logger = slog.Default() // calling Info on a nil *slog.Logger panics
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /voice", v.voice)
	return mux
}

func (v *Voice) voice(w http.ResponseWriter, r *http.Request) {

	// read entire note before doing anything with it
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(v.MaxBytes)))
	if err != nil {
		// Past the limit, the error is a *http.MaxBytesError. errors.As looks
		// for one (through any wrapping) and, if it finds it, sets tooBig.
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			v.Logger.Warn("voice note too big", "limit", tooBig.Limit)
			http.Error(w, "voice note too big", http.StatusRequestEntityTooLarge)
			return
		}
		v.Logger.Warn("couldn't read the voice note", "error", err)
		http.Error(w, "couldn't read the voice note", http.StatusBadRequest)
		return
	}

	// try and decode the wav, theoretically the post body should be wav, as my mac has already converted the raw audio and wrapped it before posting.
	wav, err := audio.DecodeWAV(bytes.NewReader(body))
	if err != nil {
		v.Logger.Warn("couldn't decode the voice note", "error", err)
		http.Error(w, "couldn't decode the WAV", http.StatusBadRequest)
		return
	}
	// measure the length of the note before encoding so if it's too long
	// don't have to start ffmpeg
	samples, err := io.ReadAll(wav.Data)
	if err != nil {
		v.Logger.Warn("couldn't read the voice note's samples", "error", err)
		http.Error(w, "couldn't decode the WAV", http.StatusBadRequest)
		return
	}
	if length := wav.Duration(len(samples)); length > v.MaxDuration {
		v.Logger.Warn("voice note too long", "length", length, "max", v.MaxDuration)
		http.Error(w, "voice note too long", http.StatusRequestEntityTooLarge)
		return
	}
	// put the data back as have read it i.e. consumed it
	wav.Data = bytes.NewReader(samples)

	buf := bytes.Buffer{}
	err = audio.EncodeMP3(r.Context(), wav, &buf)
	if err != nil {
		v.Logger.Error("couldn't encode the voice note", "error", err)
		http.Error(w, "couldn't encode the WAV", http.StatusInternalServerError)
		return
	}

	accepted := v.Say(buf.Bytes())
	if !accepted {
		v.Logger.Warn("too many voice notes waiting to play")
		http.Error(w, "too many voice notes waiting to play; try again after this song", http.StatusTooManyRequests)
		return
	}

	w.WriteHeader(http.StatusAccepted)
}
