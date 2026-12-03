package library

import (
	"bytes"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// write puts content in dir/name, making any folders on the way.
func write(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Load is forgiving, so one bad line in tracks.json can't stop the station:
// a song whose WAV is missing is left out, and a missing label photo is
// forgotten. Each is logged, since the log is the only place they show up.
func TestLoad(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "tracks.json", `[
		{"file": "a.wav", "title": "A", "art": "a.jpg"},
		{"file": "b.wav", "title": "B", "art": "missing.jpg"},
		{"file": "gone.wav", "title": "Gone"},
		{"file": "c.wav", "title": "C"}
	]`)
	for _, name := range []string{"a.wav", "b.wav", "c.wav", "art/a.jpg"} {
		write(t, dir, name, "") // load only checks that they're there
	}
	var logs bytes.Buffer

	songs, art, err := Load(dir, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}

	wantSongs := []Song{
		{Path: filepath.Join(dir, "a.wav"), Title: "A", Art: "a.jpg"},
		{Path: filepath.Join(dir, "b.wav"), Title: "B"}, // its photo forgotten
		{Path: filepath.Join(dir, "c.wav"), Title: "C"}, // and Gone left out
	}
	if !slices.Equal(songs, wantSongs) {
		t.Errorf("songs = %+v\nwant    %+v", songs, wantSongs)
	}
	wantArt := map[string]string{"a.jpg": filepath.Join(dir, "art", "a.jpg")}
	if !maps.Equal(art, wantArt) {
		t.Errorf("art = %v, want %v", art, wantArt)
	}
	for _, missing := range []string{"gone.wav", "missing.jpg"} {
		if !strings.Contains(logs.String(), missing) {
			t.Errorf("nothing logged about %s; the log was:\n%s", missing, logs.String())
		}
	}
}

// With no track list it can read, there's nothing to play, so Load fails and
// the station refuses to start.
func TestLoadFails(t *testing.T) {
	discard := slog.New(slog.DiscardHandler)

	t.Run("no tracks.json", func(t *testing.T) {
		if _, _, err := Load(t.TempDir(), discard); err == nil {
			t.Error("Load succeeded with no tracks.json")
		}
	})
	t.Run("tracks.json isn't JSON", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "tracks.json", "not JSON")
		if _, _, err := Load(dir, discard); err == nil {
			t.Error("Load succeeded with a broken tracks.json")
		}
	})
}
