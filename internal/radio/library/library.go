package library

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type Song struct {
	ID        string `json:"id"`
	FileName  string `json:"file"`
	Title     string `json:"title"`
	Performer string `json:"performer"`
	Year      int    `json:"recording_year"`
	Source    string `json:"source"`
	// Art is the file name of a photo of the record's label, in the art
	// folder next to tracks.json. Empty if there isn't one.
	Art string `json:"art"`
}

func Load(trackList string, dataDir string) (songs []Song, err error) {

	file, err := os.ReadFile(trackList)
	if err != nil {
		return nil, err
	}

	err = json.Unmarshal(file, &songs)
	if err != nil {
		return nil, err
	}

	for i := range songs {
		songs[i].FileName = filepath.Join(dataDir, songs[i].FileName)
	}

	return songs, nil
}
