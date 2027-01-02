package main

import (
	"fmt"
	"testing"
)

// BenchmarkEmbyMarkLargeLibrary mirrors 李总's library size
// (10920 items synced 2027-01-02) marking a 2000-scene global
// scan: AVDB answers 已入库 from a local set lookup in under a
// second, so TPS marking must be index lookups, not a full
// library scan per scene.
func BenchmarkEmbyMarkLargeLibrary(b *testing.B) {
	items := make([]embyItem, 0, 10920)
	for i := 0; i < 10920; i++ {
		items = append(items, embyItem{
			Name:    fmt.Sprintf("Studio%d.%02d.%02d.%02d 中文名%d", i%300, 15+i%12, 1+i%12, 1+i%28, i),
			Path:    fmt.Sprintf("/media/Studio%d/20%02d/Studio%d.%02d.%02d.%02d Title Number %d.strm", i%300, 15+i%12, i%300, 15+i%12, 1+i%12, 1+i%28, i),
			Date:    fmt.Sprintf("20%02d-%02d-%02d", 15+i%12, 1+i%12, 1+i%28),
			Studios: []string{fmt.Sprintf("Studio%d", i%300)},
			People:  []string{fmt.Sprintf("Performer %d", i%5000)},
		})
	}
	idx := buildEmbyIndex(items)
	scenes := make([]Scene, 0, 2000)
	for i := 0; i < 2000; i++ {
		scenes = append(scenes, Scene{
			Title:      fmt.Sprintf("Some Scene Title %d", i),
			Site:       fmt.Sprintf("Studio%d", i%300),
			Date:       fmt.Sprintf("2026-%02d-%02d", 1+i%12, 1+i%28),
			Performers: []string{fmt.Sprintf("Performer %d", i)},
		})
	}
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		hit := 0
		for _, sc := range scenes {
			if sceneInEmby(idx, sc) {
				hit++
			}
		}
		_ = hit
	}
}
