package tea

import (
	"testing"

	"github.com/charmbracelet/x/ansi/kitty"
)

func TestImageAltScreenEmptyContent(t *testing.T) {
	t.Parallel()
	pic := testPicture(4, 4)

	t.Run("halfblocks", func(t *testing.T) {
		it := newImageTest(t, ImageProtocolHalfBlocks, 10, 5)
		out := it.frame("draw", View{
			AltScreen: true,
			Images:    []Image{{Image: pic, X: 1, Y: 1, Width: 2, Height: 2}},
		})
		mustContain(t, "draw", out, "▀")

		// Move across 3 frames with unchanged empty Content so the incremental
		// alt-screen row-diff path (s.checked == true) runs and must clear old
		// image rows at y >= len(rows).
		it.frame("move1", View{
			AltScreen: true,
			Images:    []Image{{Image: pic, X: 1, Y: 2, Width: 2, Height: 2}},
		})
		it.frame("move2", View{
			AltScreen: true,
			Images:    []Image{{Image: pic, X: 1, Y: 0, Width: 2, Height: 2}},
		})
		for y := 2; y <= 3; y++ {
			if c := it.r.cellbuf.CellAt(1, y); c != nil && c.Content != "" && c.Content != " " {
				t.Fatalf("stale image cell left at (1,%d): %q", y, c.Content)
			}
		}
	})

	t.Run("kitty", func(t *testing.T) {
		it := newImageTest(t, ImageProtocolKitty, 10, 5)
		out := it.frame("draw", View{
			AltScreen: true,
			Images:    []Image{{Image: pic, X: 1, Y: 1, Width: 2, Height: 2}},
		})
		mustContain(t, "draw", out, "\x1b_G", string(kitty.Placeholder))

		// Clearing images while staying in alt-screen emits Kitty delete.
		out = it.frame("clear", View{AltScreen: true})
		mustContain(t, "clear", out, "\x1b_G", "a=d")
	})
}
