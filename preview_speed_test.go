package main

import (
	"strings"
	"testing"
	"time"
)

// Unpack speed batch (2027-01-02): best-3 of a scene queue ahead
// of the rest, 12 workers, dead magnets yield after 20s on the
// first background try.
func TestUnpackBestThreeFirst(t *testing.T) {
	if previewPrefetchWorkers != 12 || previewFirstTryBudget != 20*time.Second {
		t.Fatal("unpack speed limits changed without updating docs")
	}
	oldPut, oldFail := previewBacklogPut, previewFailureGetMany
	defer func() { previewBacklogPut, previewFailureGetMany = oldPut, oldFail }()
	var got []*parsedMagnet
	previewBacklogPut = func(pms []*parsedMagnet, high bool) (int, bool) {
		got = pms
		return len(pms), true
	}
	previewFailureGetMany = func([]string) map[string]previewFailure {
		return map[string]previewFailure{}
	}
	mk := func(name, hash string) Resource {
		return Resource{Name: name, Magnet: "magnet:?xt=urn:btih:" + hash, MatchStatus: "ok"}
	}
	items := []Resource{
		mk("Scene 720p", strings.Repeat("11", 20)),
		mk("Scene 2160p", strings.Repeat("22", 20)),
		mk("Scene 1080p", strings.Repeat("33", 20)),
		mk("Scene 480p", strings.Repeat("44", 20)),
		mk("Scene", strings.Repeat("55", 20)),
	}
	if n := prefetchPreviewResourcesPrio(items, true, ""); n != 5 {
		t.Fatalf("queued = %d, want 5", n)
	}
	// 2160p / 1080p / 720p are the best three: prio 3, queued first
	for i, pm := range got {
		want := 2
		if i < 3 {
			want = 3
		}
		if pm.Prio != want {
			t.Fatalf("got[%d] %s prio=%d want %d", i, pm.Hex, pm.Prio, want)
		}
	}
	if got[0].Hex != strings.Repeat("22", 20) {
		t.Fatalf("best first = %s, want 2160p hash", got[0].Hex)
	}
}
