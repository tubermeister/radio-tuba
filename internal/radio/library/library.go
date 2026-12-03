package library

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
)

type Song struct {
	Path      string `json:"file"`
	Title     string `json:"title"`
	Performer string `json:"performer"`
	Year      int    `json:"recording_year"`
	Source    string `json:"source"`
	Art       string `json:"art"` // filename of the photo of the record's label from LoC, empty if none found
}

// Load reads dataDir/tracks.json and checks it against what's actually in
// dataDir. A song whose WAV is missing is left out, and a missing label photo
// is forgotten, each with a warning in the log.
// It returns the songs, each with a Path the program can open, and the label
// photos' paths by name, for the art route.
func Load(dataDir string, logger *slog.Logger) ([]Song, map[string]string, error) {
	data, err := os.ReadFile(filepath.Join(dataDir, "tracks.json"))
	if err != nil {
		return nil, nil, err
	}

	var songs []Song
	if err := json.Unmarshal(data, &songs); err != nil {
		return nil, nil, err
	}

	for i := range songs {
		songs[i].Path = filepath.Join(dataDir, songs[i].Path)
	}

	songs = dropMissingWAVs(songs, logger)
	art := findArt(songs, dataDir, logger)
	return songs, art, nil
}

// dropMissingWAVs returns songs without the ones whose WAV isn't there.
// Otherwise a missing file would only be noticed when its turn came, as a
// song skipped, and again every round. Like a missing label photo, it's
// logged rather than stopping the station.
func dropMissingWAVs(songs []Song, logger *slog.Logger) []Song {
	return slices.DeleteFunc(songs, func(song Song) bool {
		_, err := os.Stat(song.Path)
		if err != nil {
			logger.Warn("WAV missing; the song won't be played", "song", song.Title, "error", err)
		}
		return err != nil
	})
}

// The label photos, by name, for the art route. A song whose photo is
// missing plays on without one: a typo in tracks.json shouldn't stop the
// station, but it should show up in the log.
func findArt(songs []Song, dataDir string, logger *slog.Logger) map[string]string {
	art := make(map[string]string)
	for i := range songs {
		name := songs[i].Art
		if name == "" {
			continue
		}
		path := filepath.Join(dataDir, "art", name)
		if _, err := os.Stat(path); err != nil {
			logger.Warn("label photo missing; the song will show without one", "song", songs[i].Title, "error", err)
			songs[i].Art = "" // so the page never asks for it
			continue
		}
		art[name] = path
	}
	return art
}
