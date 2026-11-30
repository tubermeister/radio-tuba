package blog

import (
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"
)

// Simulates many concurrent "users" hitting the home page and individual
// posts at the same time, against one shared ImportantThings instance. The
// real point of this test is running it under `go test -race`: since
// PostCache is built once at boot and never written to while serving,
// concurrent reads should need no locking at all — this verifies that
// design claim rather than just asserting it.
func TestConcurrentRequests_NoRace(t *testing.T) {
	const numPosts = 20
	const numWorkers = 50
	const requestsPerWorker = 20

	stuff := testPages(t, fakePostCache(numPosts))

	var wg sync.WaitGroup
	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < requestsPerWorker; i++ {
				switch i % 3 {
				case 0:
					req := httptest.NewRequest("GET", fmt.Sprintf("/?page=%d", i%5), nil)
					rr := httptest.NewRecorder()
					stuff.RenderHome(rr, req)

				case 1:
					slug := fmt.Sprintf("post-%02d", i%numPosts)
					req := httptest.NewRequest("GET", "/posts/"+slug, nil)
					req.SetPathValue("postSlug", slug)
					rr := httptest.NewRecorder()
					stuff.RenderViewPost(rr, req)

				case 2:
					// A slug that doesn't exist, to exercise the miss/404 path too.
					req := httptest.NewRequest("GET", "/posts/does-not-exist", nil)
					req.SetPathValue("postSlug", "does-not-exist")
					rr := httptest.NewRecorder()
					stuff.RenderViewPost(rr, req)
				}
			}
		}(w)
	}
	wg.Wait()
}
