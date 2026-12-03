package main

import (
	"testing"

	"radio-tuba/internal/blog"
)

// TestRealPostsLoad loads the real posts. One broken post stops the blog
// starting, so deploy.sh runs this tests before uploading anything.
func TestRealPostsLoad(t *testing.T) {
	// need to run a couple of folders up to mimic main running from the root level
	// this will only change for this test only
	t.Chdir("../..")

	// get config same way main does but input platform and radio data as they're necessary
	env := map[string]string{"PLATFORM": "DEV", "RADIO_DATA": "unused"}
	cfg, err := loadConfig(func(key string) string { return env[key] })

	if err != nil {
		t.Fatal(err)
	}

	posts, err := blog.LoadPosts(cfg.postsDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range posts {
		if page.Post.Title == "" {
			t.Errorf("%s.md has no title", page.Post.Slug)
		}
		if page.Post.CreatedAt.IsZero() {
			t.Errorf("%s.md has no date", page.Post.Slug)
		}
	}
}
