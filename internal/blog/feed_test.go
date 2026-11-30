package blog

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestBuildFeed(t *testing.T) {
	body, err := BuildFeed(fakePostCache(3), "https://barry.tube")
	if err != nil {
		t.Fatalf("BuildFeed: %v", err)
	}

	var got rss
	if err := xml.Unmarshal(body, &got); err != nil {
		t.Fatalf("feed isn't valid XML: %v", err)
	}
	if len(got.Channel.Items) != 3 {
		t.Fatalf("got %d items, want 3", len(got.Channel.Items))
	}

	// fakePostCache dates post-02 newest, so it should come first.
	first := got.Channel.Items[0]
	if first.Link != "https://barry.tube/posts/post-02" {
		t.Errorf("first item link = %q, want the newest post", first.Link)
	}
	if !strings.Contains(first.Description, "<p>body</p>") {
		t.Errorf("description should carry the rendered post HTML, got %q", first.Description)
	}
}
