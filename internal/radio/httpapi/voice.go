package httpapi

import (
	"bytes"
	"log/slog"
	"net/http"
	"time"

	"radio-tuba/internal/radio/audio"
)

type VoiceServer struct {
	MaxBytes    int
	MaxDuration time.Duration
	Logger      *slog.Logger
	Say         func(mp3 []byte) bool
}

func (vs *VoiceServer) Private() http.Handler {
	if vs.Logger == nil {
		vs.Logger = slog.Default() // calling Info on a nil *slog.Logger panics
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /voice", vs.voice)
	return securityHeaders(mux)
}

func (vs *VoiceServer) voice(w http.ResponseWriter, r *http.Request) {

	reqCap := vs.MaxBytes // this is about not letting a request fill up memory

	capped := http.MaxBytesReader(w, r.Body, int64(reqCap))

	// try and decode the wav, theoretically the post body should be wav, as my mac has already converted the raw audio and wrapped it before posting.
	wav, err := audio.DecodeWAV(capped)
	if err != nil {
		vs.Logger.Error("couldn't decode the wav", "error:", err)
		http.Error(w, "400 - couldn't decode the wav", http.StatusBadRequest)
		return

	}
	buf := bytes.Buffer{}
	err = audio.EncodeMP3(r.Context(), wav, &buf)
	if err != nil {
		vs.Logger.Error("couldn't encode the wav", "error:", err)
		http.Error(w, "500 - couldn't encode the wav", http.StatusInternalServerError)
		return
	}

	voicenoteDuration := time.Duration(buf.Len()) * time.Second / ((audio.Bitrate) / 8)

	if voicenoteDuration > vs.MaxDuration {
		vs.Logger.Error("too large a voicenote ", "error:", err)

		http.Error(w, "413 - too large a voicenote ", http.StatusRequestEntityTooLarge)
		return
	}

	accepted := vs.Say(buf.Bytes())
	if !accepted {
		vs.Logger.Error("couldn't play the voicenote", "error:", err)

		http.Error(w, "429 - couldn't play the voice note, too many queued", http.StatusTooManyRequests)
		return
	}

	w.WriteHeader(http.StatusAccepted)

}
