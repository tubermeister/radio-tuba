package blog

import (
	"bytes"
	"encoding/xml"
	"net/http"
	"slices"
	"time"
)

type rss struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Channel rssChannel `xml:"channel"`
}

type rssChannel struct {
	Title       string    `xml:"title"`
	Link        string    `xml:"link"`
	Description string    `xml:"description"`
	Items       []rssItem `xml:"item"`
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	GUID        string `xml:"guid"`
	PubDate     string `xml:"pubDate"`
	Description string `xml:"description"`
}

// BuildFeed renders every post as an RSS 2.0 feed, newest first. Feed
// readers need absolute URLs, so links are built from baseURL.
func BuildFeed(posts []PostPageData, baseURL string) ([]byte, error) {
	// sort a copy, so the caller's slice is left as it was
	posts = slices.Clone(posts)
	slices.SortFunc(posts, func(a, b PostPageData) int {
		return b.Post.CreatedAt.Compare(a.Post.CreatedAt)
	})

	feed := rss{
		Version: "2.0",
		Channel: rssChannel{
			Title:       "The Blog of Barry",
			Link:        baseURL + "/",
			Description: "The Blog of Barry",
		},
	}
	for _, p := range posts {
		link := baseURL + "/posts/" + p.Post.Slug
		feed.Channel.Items = append(feed.Channel.Items, rssItem{
			Title:   p.Post.Title,
			Link:    link,
			GUID:    link,
			PubDate: p.Post.CreatedAt.Format(time.RFC1123Z),
			// the full post, so it can be read entirely inside a feed reader
			// encoding/xml escapes the HTML, which is how RSS expects it
			Description: string(p.HTMLBody),
		})
	}

	body, err := xml.MarshalIndent(feed, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), body...), nil
}

// FeedHandler serves a feed that was built once at startup
func FeedHandler(feed []byte) http.HandlerFunc {
	// called once at startup just after the feed is built, so now is when this
	// feed was made
	built := time.Now()
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		// ServeContent used here as has a last-modified header
		// so when nothing has changed will answer 304 instead of whole feed again
		http.ServeContent(w, r, "feed.xml", built, bytes.NewReader(feed))
	}
}
