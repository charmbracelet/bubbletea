package tea

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"
	"github.com/charmbracelet/x/exp/golden"
)

// testPicture returns a w×h picture with a different color in each pixel.
func testPicture(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 255 / w), G: uint8(y * 255 / h), B: 0x80, A: 0xff})
		}
	}
	return img
}

// imageTest drives a renderer with small cells, so sequences stay short.
type imageTest struct {
	t   *testing.T
	r   *cursedRenderer
	out bytes.Buffer
	log bytes.Buffer
}

func newImageTest(t *testing.T, protocol ImageProtocol, width, height int) *imageTest {
	t.Helper()
	it := &imageTest{t: t}
	it.r = newCursedRenderer(&it.out, []string{"TERM=xterm-256color"}, width, height)
	it.r.setColorProfile(colorprofile.TrueColor)
	it.r.kittyHi = 1
	it.r.setImageCaps(imageCaps{protocol: protocol, cellW: 2, cellH: 4})
	it.r.start()
	return it
}

// frame renders v and returns what was written to the terminal.
func (it *imageTest) frame(step string, v View) string {
	it.t.Helper()
	it.r.render(v)
	if _, err := it.r.flush(false); err != nil {
		it.t.Fatal(err)
	}
	return it.take(step)
}

// sixelData matches the data of a Sixel image, whose palette order isn't
// stable, and pngData a base64 PNG and its size, whose bytes depend on the Go
// version.
var (
	sixelData = regexp.MustCompile(`(\x1bP0;1q)"1;1;(\d+);(\d+)[^\x1b]*`)
	pngData   = regexp.MustCompile(`size=\d+|iVBORw0KGgo[A-Za-z0-9+/=]*`)
)

// take returns what was written to the terminal since the last step, and
// adds it to the log for the golden file.
func (it *imageTest) take(step string) string {
	s := it.out.String()
	it.out.Reset()
	logged := sixelData.ReplaceAllString(s, "$1<$2×$3 sixel>")
	logged = pngData.ReplaceAllStringFunc(logged, func(m string) string {
		if strings.HasPrefix(m, "size=") {
			return "size=<n>"
		}
		return "<png>"
	})
	fmt.Fprintf(&it.log, "%s:\n%q\n\n", step, logged)
	return s
}

func (it *imageTest) close(step string) string {
	it.t.Helper()
	if _, err := it.r.flush(true); err != nil {
		it.t.Fatal(err)
	}
	if err := it.r.close(false); err != nil {
		it.t.Fatal(err)
	}
	return it.take(step)
}

func (it *imageTest) golden() {
	it.t.Helper()
	golden.RequireEqual(it.t, it.log.Bytes())
}

// imageView returns a view of three lines of text with pictures.
func imageView(images ...Image) View {
	v := NewView("abcdefgh\nijklmnop\nqrstuvwx")
	v.Images = images
	return v
}

func mustContain(t *testing.T, step, s string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(s, w) {
			t.Errorf("%s: output %q doesn't contain %q", step, s, w)
		}
	}
}

func mustNotContain(t *testing.T, step, s string, unwanted ...string) {
	t.Helper()
	for _, w := range unwanted {
		if strings.Contains(s, w) {
			t.Errorf("%s: output %q contains %q", step, s, w)
		}
	}
}

const (
	kittyUploadSeq = "a=T" // followed by the base64 PNG
	kittyDeleteSeq = "a=d"
	sixelSeq       = "\x1bP0;1q"
	iterm2Seq      = "\x1b]1337;File="
)

// The picture is sent once. Moving it only moves the placeholders, and
// removing it deletes it.
func TestImagesKitty(t *testing.T) {
	t.Parallel()
	pic := testPicture(4, 8)
	it := newImageTest(t, ImageProtocolKitty, 10, 3)

	s := it.frame("draw", imageView(Image{Image: pic, X: 2, Width: 2, Height: 2}))
	mustContain(t, "draw", s, kittyUploadSeq+";iVBORw0KGgo", "U=1", "c=2,r=2", "\U0010EEEE")

	if s := it.frame("unchanged", imageView(Image{Image: pic, X: 2, Width: 2, Height: 2})); s != "" {
		t.Errorf("unchanged: wrote %q", s)
	}

	s = it.frame("move", imageView(Image{Image: pic, X: 3, Y: 1, Width: 2, Height: 2}))
	mustContain(t, "move", s, "\U0010EEEE")
	mustNotContain(t, "move", s, kittyUploadSeq, kittyDeleteSeq)

	s = it.frame("remove", imageView())
	mustContain(t, "remove", s, kittyDeleteSeq, "d=I")
	mustNotContain(t, "remove", s, "\U0010EEEE")

	s = it.frame("resize", imageView(Image{Image: pic, X: 2, Width: 3, Height: 2}))
	mustContain(t, "resize", s, kittyUploadSeq, "c=3,r=2")

	// The picture it replaces is deleted once the frame no longer shows it,
	// so a frame shown before it's done doesn't leave a hole.
	s = it.frame("grow", imageView(Image{Image: pic, X: 2, Width: 4, Height: 2}))
	up, del, cell := strings.Index(s, kittyUploadSeq), strings.Index(s, kittyDeleteSeq), strings.LastIndex(s, "\U0010EEEE")
	if up < 0 || cell < 0 || del < cell {
		t.Errorf("grow: the old picture isn't deleted after the new one is shown: %q", s)
	}
	it.golden()
}

// kittyShown is what a screen cell shows of a Kitty image.
type kittyShown struct{ id, col, row int }

// kittyCells returns what the placeholders in the screen buffer show, with
// the row and column read back from their diacritics.
func (it *imageTest) kittyCells() map[image.Point]kittyShown {
	it.t.Helper()
	index := make(map[rune]int)
	for i := range kittyMaxCells {
		index[kitty.Diacritic(i)] = i
	}
	if len(index) != kittyMaxCells || kitty.Diacritic(kittyMaxCells) != kitty.Diacritic(0) {
		it.t.Fatalf("there are not %d diacritics", kittyMaxCells)
	}
	cells := make(map[image.Point]kittyShown)
	for y := range it.r.cellbuf.Height() {
		for x := range it.r.cellbuf.Width() {
			c := it.r.cellbuf.CellAt(x, y)
			if r := []rune(c.Content); len(r) == 4 && r[0] == kitty.Placeholder {
				fg, ok := c.Style.Fg.(ansi.IndexedColor)
				if !ok {
					it.t.Fatalf("placeholder with foreground %v", c.Style.Fg)
				}
				cells[image.Pt(x, y)] = kittyShown{index[r[3]]<<24 | int(fg), index[r[2]], index[r[1]]}
			}
		}
	}
	return cells
}

var kittyUploadData = regexp.MustCompile("\x1b_G([^;]*);([^\x1b]*)\x1b")

// uploads returns the pictures uploaded by s, by image ID.
func (it *imageTest) uploads(s string) map[int]image.Image {
	it.t.Helper()
	data := make(map[int]string)
	var id int
	for _, m := range kittyUploadData.FindAllStringSubmatch(s, -1) {
		if strings.Contains(m[1], kittyUploadSeq) {
			_, rest, _ := strings.Cut(","+m[1], ",i=")
			if _, err := fmt.Sscanf(rest, "%d", &id); err != nil {
				it.t.Fatal(err)
			}
		}
		data[id] += m[2]
	}
	imgs := make(map[int]image.Image)
	for id, d := range data {
		img, err := png.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(d)))
		if err != nil {
			it.t.Fatal(err)
		}
		imgs[id] = img
	}
	return imgs
}

// Kitty numbers the rows and columns of an image with 297 diacritics, so
// bigger images are uploaded in parts, and only the parts on screen.
func TestImagesKittyBig(t *testing.T) {
	const cw, ch = 2, 4 // see newImageTest
	pic := testPicture(500, 400)

	// check fails unless every cell of the screen shows its part of im.
	check := func(t *testing.T, it *imageTest, uploads map[int]image.Image, im Image) {
		t.Helper()
		canvas, _ := fitImage(im.Image, im.Fit, im.Width, im.Height, cw, ch, cw, ch)
		cells := it.kittyCells()
		screen := image.Rect(0, 0, it.r.width, it.r.height)
		if want := screen.Intersect(image.Rect(im.X, im.Y, im.X+im.Width, im.Y+im.Height)); len(cells) != want.Dx()*want.Dy() {
			t.Fatalf("%d cells show the image, want %d", len(cells), want.Dx()*want.Dy())
		}
		for at, c := range cells {
			part := uploads[c.id]
			if part == nil {
				t.Fatalf("cell %v shows image %d, which isn't uploaded", at, c.id)
			}
			got := part.At(c.col*cw, c.row*ch)
			want := canvas.At((at.X-im.X)*cw, (at.Y-im.Y)*ch)
			if color.NRGBAModel.Convert(got) != want {
				t.Fatalf("cell %v shows %v, want %v", at, got, want)
			}
		}
	}

	t.Run("wide", func(t *testing.T) {
		it := newImageTest(t, ImageProtocolKitty, 400, 3)
		im := Image{Image: pic, Width: 400, Height: 3, Fit: FitStretch}
		s := it.frame("draw", imageView(im))
		mustContain(t, "draw", s, "c=297,r=3", "c=103,r=3")
		check(t, it, it.uploads(s), im)

		if s := it.close("close"); strings.Count(s, kittyDeleteSeq) != 2 {
			t.Errorf("closing should delete both parts, got %q", s)
		}
	})

	t.Run("tall", func(t *testing.T) {
		it := newImageTest(t, ImageProtocolKitty, 8, 3)
		im := Image{Image: pic, Width: 8, Height: 700, Fit: FitStretch}
		uploads := make(map[int]image.Image)
		for _, step := range []struct{ y, uploads int }{
			{0, 1}, {-294, 0}, {-296, 1}, {-593, 1}, {-697, 0}, {0, 0},
		} {
			im.Y = step.y
			s := it.frame("scroll", imageView(im))
			sent := it.uploads(s)
			if len(sent) != step.uploads {
				t.Errorf("at %d: %d uploads, want %d", step.y, len(sent), step.uploads)
			}
			for id, img := range sent {
				uploads[id] = img
			}
			check(t, it, uploads, im)
		}
		if s := it.frame("remove", imageView()); strings.Count(s, kittyDeleteSeq) != 3 {
			t.Errorf("removing should delete all parts, got %q", s)
		}
	})
}

// Sixel and iTerm2 images are drawn over the text, so they're drawn again
// only when they move or the text renderer writes over them.
func TestImagesOverText(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		protocol ImageProtocol
		seq      string
	}{
		{ImageProtocolSixel, sixelSeq},
		{ImageProtocolITerm2, iterm2Seq},
	} {
		t.Run(tt.protocol.String(), func(t *testing.T) {
			t.Parallel()
			pic := testPicture(4, 8)
			img := Image{Image: pic, X: 2, Width: 2, Height: 2}
			it := newImageTest(t, tt.protocol, 10, 3)

			s := it.frame("draw", imageView(img))
			mustContain(t, "draw", s, tt.seq)

			if s := it.frame("unchanged", imageView(img)); s != "" {
				t.Errorf("unchanged: wrote %q", s)
			}

			v := imageView(img)
			v.Content = "abcdefgX\nijklmnop\nqrstuvwx"
			s = it.frame("text changed right of the image", v)
			mustNotContain(t, "text changed right of the image", s, tt.seq)

			v.Content = "Xbcdefgx\nijklmnop\nqrstuvwx"
			s = it.frame("text changed on both sides of the image", v)
			mustNotContain(t, "text changed on both sides of the image", s, tt.seq)

			// The cells under the image keep the background of the text, so
			// changing it writes them.
			v.Content = "Xb\x1b[41mcd\x1b[mefgx\nijklmnop\nqrstuvwx"
			s = it.frame("background under the image changed", v)
			mustContain(t, "background under the image changed", s, tt.seq)

			// A changed row holding a wide cell is written whole.
			v.Content = "Xb\x1b[41mcd\x1b[mefg世\nijklmnop\nqrstuvwx"
			s = it.frame("wide cell added", v)
			mustContain(t, "wide cell added", s, tt.seq)

			v.Content = "Xb\x1b[41mcd\x1b[mefg世\nijklmnop\nqrstuvwX"
			s = it.frame("text changed below the image", v)
			mustNotContain(t, "text changed below the image", s, tt.seq)

			v.Images = []Image{{Image: pic, X: 4, Width: 2, Height: 2}}
			s = it.frame("move", v)
			mustContain(t, "move", s, tt.seq)

			v.Images = nil
			s = it.frame("remove", v)
			mustNotContain(t, "remove", s, tt.seq)
			it.golden()
		})
	}
}

// Overlapping images: the later one is drawn over the earlier one, and an
// image is drawn again when one over it goes away.
func TestImagesOverlap(t *testing.T) {
	t.Parallel()
	a, b := testPicture(4, 8), testPicture(2, 4)
	it := newImageTest(t, ImageProtocolSixel, 10, 3)

	both := imageView(Image{Image: a, X: 1, Width: 2, Height: 2}, Image{Image: b, X: 2, Width: 2, Height: 2})
	s := it.frame("draw", both)
	if n := strings.Count(s, sixelSeq); n != 2 {
		t.Errorf("draw: drew %d images, want 2", n)
	}

	s = it.frame("remove the top one", imageView(Image{Image: a, X: 1, Width: 2, Height: 2}))
	if n := strings.Count(s, sixelSeq); n != 1 {
		t.Errorf("remove the top one: drew %d images, want 1", n)
	}
	it.golden()
}

func TestImagesReorder(t *testing.T) {
	t.Parallel()
	a := Image{Image: testPicture(4, 8), X: 1, Width: 2, Height: 2}
	b := Image{Image: testPicture(2, 4), X: 2, Width: 2, Height: 2}
	c := Image{Image: testPicture(3, 6), X: 6, Width: 2, Height: 2}
	for _, tt := range []struct {
		protocol ImageProtocol
		seq      string
	}{
		{ImageProtocolSixel, sixelSeq},
		{ImageProtocolITerm2, iterm2Seq},
	} {
		it := newImageTest(t, tt.protocol, 10, 3)
		seq := regexp.MustCompile(regexp.QuoteMeta(tt.seq) + `[^\x1b]*`)
		first := seq.FindAllString(it.frame("draw", imageView(a, b, c)), -1)
		if len(first) != 3 {
			t.Fatalf("%s: drew %d images, want 3", tt.protocol, len(first))
		}
		s := it.frame("bring a to the front", imageView(b, c, a))
		got := seq.FindAllString(s, -1)
		if len(got) != 2 || got[0] != first[1] || got[1] != first[0] {
			t.Errorf("%s: expected to redraw only b then a, got %d images", tt.protocol, len(got))
		}
		s = it.frame("move c behind both", imageView(c, b, a))
		if strings.Contains(s, tt.seq) {
			t.Errorf("%s: redrew images that did not change their overlap", tt.protocol)
		}
	}
}

// Images are removed when the renderer closes, as it does on quit, suspend,
// and exec, and come back when it starts again.
func TestImagesCleanup(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		protocol ImageProtocol
		seq      string
	}{
		{ImageProtocolKitty, kittyUploadSeq},
		{ImageProtocolSixel, sixelSeq},
		{ImageProtocolITerm2, iterm2Seq},
		{ImageProtocolHalfBlocks, "▀"},
	} {
		t.Run(tt.protocol.String(), func(t *testing.T) {
			t.Parallel()
			pic := testPicture(4, 8)
			v := imageView(Image{Image: pic, X: 2, Width: 2, Height: 2})
			it := newImageTest(t, tt.protocol, 10, 3)
			it.frame("draw", v)

			// A resize erases the screen, so the images are drawn again.
			it.r.resize(12, 3)
			s := it.frame("resize", v)
			if tt.protocol == ImageProtocolKitty {
				// The terminal still has the picture.
				mustContain(t, "resize", s, "\U0010EEEE")
				mustNotContain(t, "resize", s, kittyUploadSeq)
			} else {
				mustContain(t, "resize", s, tt.seq)
			}

			// Switching screens: Kitty keeps images for each screen.
			v.AltScreen = true
			s = it.frame("alt screen", v)
			mustContain(t, "alt screen", s, tt.seq)
			if tt.protocol == ImageProtocolKitty {
				del, sw := strings.Index(s, kittyDeleteSeq), strings.Index(s, "\x1b[?1049h")
				if del < 0 || del > sw {
					t.Errorf("alt screen: images not deleted before the switch: %q", s)
				}
			}
			v.AltScreen = false
			it.frame("main screen", v)

			s = it.close("close")
			mustContain(t, "close", s, "\x1b[2X")
			if tt.protocol == ImageProtocolKitty {
				mustContain(t, "close", s, kittyDeleteSeq)
			}
			mustNotContain(t, "close", s, tt.seq)

			it.r.start()
			s = it.frame("start", v)
			mustContain(t, "start", s, tt.seq)
			it.golden()
		})
	}
}

// Running a program in the terminal removes the images before it starts.
func TestImagesClearView(t *testing.T) {
	t.Parallel()
	it := newImageTest(t, ImageProtocolKitty, 10, 3)
	it.frame("draw", imageView(Image{Image: testPicture(4, 8), X: 2, Width: 2, Height: 2}))
	it.r.clearView()
	if _, err := it.r.flush(true); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "clear view", it.take("clear view"), kittyDeleteSeq)
}

// Images are cut off at the edges of the screen, and at the bottom of an
// inline view.
func TestImagesClip(t *testing.T) {
	t.Parallel()
	for _, protocol := range []ImageProtocol{ImageProtocolHalfBlocks, ImageProtocolKitty, ImageProtocolSixel, ImageProtocolITerm2} {
		t.Run(protocol.String(), func(t *testing.T) {
			t.Parallel()
			pic := testPicture(8, 16)
			it := newImageTest(t, protocol, 10, 3)
			it.frame("left and top", imageView(Image{Image: pic, X: -1, Y: -1, Width: 4, Height: 4}))
			it.frame("right and bottom of the view", imageView(Image{Image: pic, X: 8, Y: 1, Width: 4, Height: 4}))
			it.frame("outside", imageView(Image{Image: pic, X: 20, Width: 4, Height: 4}))
			it.golden()
		})
	}

	// Only the visible cells get placeholders, naming the part of the
	// picture they show.
	it := newImageTest(t, ImageProtocolKitty, 10, 3)
	it.r.render(imageView(Image{Image: testPicture(8, 16), X: -1, Y: -1, Width: 4, Height: 4}))
	if _, err := it.r.flush(false); err != nil {
		t.Fatal(err)
	}
	got := it.r.cellbuf.CellAt(0, 0).Content
	want := string([]rune{'\U0010EEEE', '\u030D', '\u030D', '\u030D'}) // row 1, column 1, high byte 1
	if got != want {
		t.Errorf("top-left cell = %q, want %q", got, want)
	}
	if c := it.r.cellbuf.CellAt(3, 0); c.Content != "d" {
		t.Errorf("cell right of the image = %q, want %q", c.Content, "d")
	}
}

// Without graphics, images are drawn with half blocks of two colors.
func TestImagesHalfBlocks(t *testing.T) {
	t.Parallel()
	pic := image.NewNRGBA(image.Rect(0, 0, 1, 2))
	red, blue := color.NRGBA{R: 0xff, A: 0xff}, color.NRGBA{B: 0xff, A: 0xff}
	pic.SetNRGBA(0, 0, red)
	pic.SetNRGBA(0, 1, blue)

	it := newImageTest(t, ImageProtocolHalfBlocks, 10, 3)
	it.r.render(imageView(Image{Image: pic, X: 1, Y: 1, Width: 1, Height: 1}, Image{Image: pic, X: 3, Width: 1, Height: 1, Fit: FitStretch}))
	if _, err := it.r.flush(false); err != nil {
		t.Fatal(err)
	}
	c := it.r.cellbuf.CellAt(1, 1)
	if c.Content != "▀" || !colorEqual(c.Style.Fg, red) || !colorEqual(c.Style.Bg, blue) {
		t.Errorf("cell = %q fg %v bg %v, want ▀ red on blue", c.Content, c.Style.Fg, c.Style.Bg)
	}
	it.take("draw")
	it.golden()

	// Transparent halves show the terminal's background.
	if c := halfBlockCell(color.NRGBA{}, blue, nil); c.Content != "▄" || !colorEqual(c.Style.Fg, blue) || c.Style.Bg != nil {
		t.Errorf("transparent top = %q fg %v bg %v, want ▄ blue", c.Content, c.Style.Fg, c.Style.Bg)
	}
	if c := halfBlockCell(color.NRGBA{}, color.NRGBA{}, nil); !c.Equal(&uv.EmptyCell) {
		t.Errorf("transparent cell = %+v, want empty", c)
	}
}

// Images aren't drawn until the terminal has been checked, but their cells
// are kept free.
func TestImagesBeforeCheck(t *testing.T) {
	t.Parallel()
	it := newImageTest(t, ImageProtocolAuto, 10, 3)
	s := it.frame("draw", imageView(Image{Image: testPicture(4, 8), X: 2, Width: 2, Height: 2}))
	mustNotContain(t, "draw", s, "cd", "kl")

	it.r.setImageCaps(imageCaps{protocol: ImageProtocolSixel, cellW: 2, cellH: 4})
	if _, err := it.r.flush(false); err != nil {
		t.Fatal(err)
	}
	mustContain(t, "checked", it.take("checked"), sixelSeq)
}

func TestImageBox(t *testing.T) {
	t.Parallel()
	pic := testPicture(200, 100)
	for _, tt := range []struct {
		name       string
		img        Image
		maxW, maxH int
		cols, rows int
	}{
		{"both set", Image{Width: 7, Height: 3}, 80, 24, 7, 3},
		{"width set", Image{Width: 20}, 80, 24, 20, 5},
		{"height set", Image{Height: 5}, 80, 24, 20, 5},
		{"natural", Image{}, 80, 24, 20, 5},
		{"natural, too wide", Image{}, 10, 24, 10, 3},
		{"natural, scrolled", Image{X: -5, Y: -40}, 80, 24, 20, 5},
		{"negative", Image{Width: -3}, 80, 24, 20, 5},
	} {
		tt.img.Image = pic
		cols, rows := imageBox(tt.img, 10, 20, tt.maxW, tt.maxH)
		if cols != tt.cols || rows != tt.rows {
			t.Errorf("%s: box = %d×%d, want %d×%d", tt.name, cols, rows, tt.cols, tt.rows)
		}
	}
}

func TestFitImage(t *testing.T) {
	t.Parallel()
	pic := testPicture(20, 10) // twice as wide as tall
	for _, tt := range []struct {
		fit Fit
		pic image.Rectangle
	}{
		// A 4×4-cell box of 10×20-pixel cells is 40×80 pixels. The picture
		// is 40×20, one row tall, centered on a cell boundary.
		{FitContain, image.Rect(0, 20, 40, 40)},
		{FitCover, image.Rect(0, 0, 40, 80)},
		{FitStretch, image.Rect(0, 0, 40, 80)},
	} {
		canvas, got := fitImage(pic, tt.fit, 4, 4, 10, 20, 10, 20)
		if got != tt.pic {
			t.Errorf("fit %d: picture at %v, want %v", tt.fit, got, tt.pic)
		}
		if a := canvas.NRGBAAt(0, 0).A; tt.fit == FitContain && a != 0 {
			t.Errorf("fit %d: corner outside the picture has alpha %d", tt.fit, a)
		}
	}
}

func TestChooseImageProtocol(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		env     []string
		profile colorprofile.Profile
		kitty   bool
		sixel   bool
		version string
		want    ImageProtocol
	}{
		{"kitty", []string{"TERM=xterm-kitty"}, colorprofile.TrueColor, true, false, "kitty(0.40.0)", ImageProtocolKitty},
		{"ghostty", []string{"TERM=xterm-ghostty"}, colorprofile.TrueColor, true, false, "ghostty 1.2.0", ImageProtocolKitty},
		{"rex", []string{"TERM=xterm-256color", "TERM_PROGRAM=rex"}, colorprofile.TrueColor, true, false, "rex 1.0.1", ImageProtocolKitty},
		{"rex without the kitty answer", []string{"TERM=xterm-256color", "TERM_PROGRAM=rex"}, colorprofile.TrueColor, false, false, "rex 1.0.1", ImageProtocolHalfBlocks},
		{"tmux in rex", []string{"TERM=tmux-256color", "TMUX=/tmp/tmux", "TERM_PROGRAM=tmux"}, colorprofile.ANSI256, true, false, "rex 1.0.1", ImageProtocolKitty},
		{"rex-like name", []string{"TERM=xterm-256color"}, colorprofile.TrueColor, true, false, "rexterm 2", ImageProtocolHalfBlocks},
		{"kitty without 256 colors", []string{"TERM=xterm-kitty"}, colorprofile.ANSI, true, false, "kitty(0.40.0)", ImageProtocolHalfBlocks},
		{"kitty query only", []string{"TERM=xterm-256color"}, colorprofile.TrueColor, true, true, "Konsole", ImageProtocolSixel},
		{"wezterm", []string{"TERM_PROGRAM=WezTerm"}, colorprofile.TrueColor, false, true, "WezTerm 20240203", ImageProtocolITerm2},
		{"iterm2 over ssh", []string{"LC_TERMINAL=iTerm2"}, colorprofile.TrueColor, false, false, "", ImageProtocolITerm2},
		{"foot", []string{"TERM=foot"}, colorprofile.TrueColor, false, true, "foot(1.20.0)", ImageProtocolSixel},
		{"no graphics", []string{"TERM=xterm-256color"}, colorprofile.TrueColor, false, false, "", ImageProtocolHalfBlocks},
		{"tmux in kitty", []string{"TERM=tmux-256color", "TMUX=/tmp/tmux"}, colorprofile.ANSI256, true, true, "kitty(0.40.0)", ImageProtocolKitty},
		{"tmux with sixel", []string{"TERM=tmux-256color", "TMUX=/tmp/tmux"}, colorprofile.ANSI256, false, true, "", ImageProtocolSixel},
		{"tmux in iterm2", []string{"TMUX=/tmp/tmux", "LC_TERMINAL=iTerm2"}, colorprofile.TrueColor, false, false, "", ImageProtocolHalfBlocks},
		{"screen", []string{"TERM=screen", "STY=1.pts"}, colorprofile.TrueColor, true, true, "kitty(0.40.0)", ImageProtocolHalfBlocks},
	} {
		if got := chooseImageProtocol(tt.env, tt.profile, &imageQuery{kitty: tt.kitty, sixel: tt.sixel, name: tt.version}); got != tt.want {
			t.Errorf("%s: got %s, want %s", tt.name, got, tt.want)
		}
	}

	// A terminal that says what it supports doesn't need a name we know.
	q := &imageQuery{kittyFeatures: true, sixel: true, name: "new 1.0"}
	for profile, want := range map[colorprofile.Profile]ImageProtocol{
		colorprofile.TrueColor: ImageProtocolKitty,
		colorprofile.ANSI:      ImageProtocolSixel,
	} {
		if got := chooseImageProtocol([]string{"TERM=xterm-256color"}, profile, q); got != want {
			t.Errorf("feature query, %s: got %s, want %s", profile, got, want)
		}
	}
}

// imageTerminal answers the image support queries like a terminal would.
type imageTerminal struct {
	mu      sync.Mutex
	out     bytes.Buffer
	input   io.Writer
	replies string
	sent    bool
	later   []string // answers to the cell size queries after the first
	da1     string   // the answer to a DA1 request sent before the check
}

func (f *imageTerminal) Write(b []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.out.Write(b)
	if bytes.Contains(b, []byte("\x1b[16t")) {
		switch {
		case !f.sent:
			f.sent = true
			_, _ = io.WriteString(f.input, f.replies)
		case len(f.later) > 0:
			_, _ = io.WriteString(f.input, f.later[0])
			f.later = f.later[1:]
		}
	} else if f.da1 != "" && bytes.Contains(b, []byte(ansi.RequestPrimaryDeviceAttributes)) {
		_, _ = io.WriteString(f.input, f.da1)
	}
	return len(b), nil
}

func (f *imageTerminal) String() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.out.String()
}

type imageSupportModel struct {
	support chan ImageSupportMsg
}

func (m imageSupportModel) Init() Cmd { return nil }

func (m imageSupportModel) Update(msg Msg) (Model, Cmd) {
	if msg, ok := msg.(ImageSupportMsg); ok {
		m.support <- msg
		return m, Quit
	}
	return m, nil
}

func (m imageSupportModel) View() View {
	return imageView(Image{Image: testPicture(4, 4), Width: 2, Height: 2})
}

// The first view with an image checks the terminal, and the answers pick how
// images are drawn.
func TestImageSupportQuery(t *testing.T) {
	t.Parallel()
	const (
		kittyOK  = "\x1b_Gi=7577;OK\x1b\\"
		cellSize = "\x1b[6;22;11t"
	)
	for _, tt := range []struct {
		name          string
		env           []string
		replies       string
		want          ImageProtocol
		noPassthrough bool // tmux says passthrough is off
		slow          bool // the check waits for its timeout
	}{
		{"kitty", []string{"TERM=xterm-kitty"}, kittyOK + "\x1bP>|kitty(0.40.0)\x1b\\" + cellSize + "\x1b[?62;52c", ImageProtocolKitty, false, false},
		// A terminal we don't know by name can say what it supports.
		{"feature query", []string{"TERM=xterm-256color"}, kittyOK + "\x1b_Gi=7578,e=T,f=100,U=1;OK\x1b\\" + "\x1bP>|new 1.0\x1b\\" + cellSize + "\x1b[?62;4;22c", ImageProtocolKitty, false, false},
		{"feature query, no placeholders", []string{"TERM=xterm-256color"}, kittyOK + "\x1b_Gi=7578,e=T,f=100;OK\x1b\\" + cellSize + "\x1b[?62;4;22c", ImageProtocolSixel, false, false},
		{"feature query, no PNG", []string{"TERM=xterm-256color"}, kittyOK + "\x1b_Gi=7578,e=T,U=1;OK\x1b\\" + cellSize + "\x1b[?62;4;22c", ImageProtocolSixel, false, false},
		{"feature query, not understood", []string{"TERM=xterm-256color"}, kittyOK + "\x1b_Gi=7578;OK\x1b\\" + cellSize + "\x1b[?62;4;22c", ImageProtocolSixel, false, false},
		{"feature query, error", []string{"TERM=xterm-256color"}, kittyOK + "\x1b_Gi=7578,f=100,U=1;EINVAL:no data\x1b\\" + cellSize + "\x1b[?62;4;22c", ImageProtocolSixel, false, false},
		{"tmux, feature query", []string{"TERM=tmux-256color", "TMUX=/tmp/tmux"}, "\x1bP>|tmux 3.5\x1b\\" + cellSize + "\x1b[?1;2;4c" +
			kittyOK + "\x1b_Gi=7578,e=T,f=100,U=1;OK\x1b\\" + "\x1bP>|new 1.0\x1b\\" + "\x1b[?62;52c", ImageProtocolKitty, false, false},
		{"sixel", []string{"TERM=foot"}, "\x1bP>|foot(1.20.0)\x1b\\" + cellSize + "\x1b[?62;4;22c", ImageProtocolSixel, false, false},
		{"no graphics", []string{"TERM=xterm-256color"}, cellSize + "\x1b[?62;22c", ImageProtocolHalfBlocks, false, false},
		// tmux answers first, then the terminal it runs in, through
		// passthrough.
		{"tmux in kitty", []string{"TERM=tmux-256color", "TMUX=/tmp/tmux"}, "\x1bP>|tmux 3.5\x1b\\" + cellSize + "\x1b[?1;2;4c" +
			kittyOK + "\x1bP>|kitty(0.40.0)\x1b\\" + "\x1b[?62;52c", ImageProtocolKitty, false, false},
		// Without passthrough, only tmux is asked, which can't tell whether
		// the terminal it runs in draws Sixel.
		{"tmux without passthrough", []string{"TERM=tmux-256color", "TMUX=/tmp/tmux"}, cellSize + "\x1b[?1;2;4c", ImageProtocolHalfBlocks, true, false},
		// With passthrough, but the terminal tmux runs in doesn't answer in
		// time.
		{"tmux, terminal silent", []string{"TERM=tmux-256color", "TMUX=/tmp/tmux"}, cellSize + "\x1b[?1;2;4c", ImageProtocolHalfBlocks, false, true},
		// tmux draws Sixel only when the terminal it runs in does.
		{"tmux in foot", []string{"TERM=tmux-256color", "TMUX=/tmp/tmux"}, cellSize + "\x1b[?1;2;4c" +
			"\x1bP>|foot(1.20.0)\x1b\\" + "\x1b[?62;4;22c", ImageProtocolSixel, false, false},
		{"tmux in a terminal without sixel", []string{"TERM=tmux-256color", "TMUX=/tmp/tmux"}, cellSize + "\x1b[?1;2;4c" +
			"\x1b[?62;22c", ImageProtocolHalfBlocks, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pr, pw := io.Pipe()
			defer func() { _ = pw.Close() }()
			term := &imageTerminal{input: pw, replies: tt.replies}
			m := imageSupportModel{support: make(chan ImageSupportMsg, 1)}
			p := NewProgram(m,
				WithContext(t.Context()),
				WithInput(pr),
				WithOutput(term),
				WithEnvironment(tt.env),
				WithColorProfile(colorprofile.TrueColor),
				WithWindowSize(10, 3),
				WithoutSignals(),
			)
			p.tmuxPassthrough = func(uv.Environ) (bool, bool) { return !tt.noPassthrough, true }
			done := make(chan error, 1)
			start := time.Now()
			go func() {
				_, err := p.Run()
				done <- err
			}()

			select {
			case msg := <-m.support:
				if msg.Protocol != tt.want || msg.CellWidth != 11 || msg.CellHeight != 22 {
					t.Errorf("support = %+v, want %s with 11×22 cells", msg, tt.want)
				}
				if took := time.Since(start); took >= imageQueryTimeout != tt.slow {
					t.Errorf("the check took %s", took)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("no ImageSupportMsg; output %q", term.String())
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}

			r := p.renderer.(*cursedRenderer) //nolint:forcetypeassert
			r.mu.Lock()
			caps := r.imgCaps
			r.mu.Unlock()
			if caps.protocol != tt.want || caps.cellW != 11 || caps.cellH != 22 {
				t.Errorf("renderer caps = %+v, want %s with 11×22 cells", caps, tt.want)
			}
			inTmux := strings.Contains(strings.Join(tt.env, " "), "TMUX=")
			if caps.tmux != inTmux {
				t.Errorf("renderer caps tmux = %v, want %v", caps.tmux, inTmux)
			}

			// Inside tmux, modifyOtherKeys is off from before the check's
			// queries until the check ends, and only when they go through
			// passthrough.
			out := term.String()
			if asked := strings.Contains(out, "a=q,i=7578,e=T,f=100,U=1"); asked == tt.noPassthrough {
				t.Errorf("asked for Kitty features: %v, want %v", asked, !tt.noPassthrough)
			}
			query := strings.Index(out, "\x1bPtmux;")
			off := strings.Index(out, ansi.ResetModifyOtherKeys)
			on := strings.Index(out, ansi.SetModifyOtherKeys2)
			switch {
			case tt.noPassthrough && (query >= 0 || off >= 0 && off < on):
				t.Errorf("passthrough at %d, modifyOtherKeys off at %d, without passthrough: %q", query, off, out)
			case tt.noPassthrough:
			case inTmux && (off < 0 || off > query || on < query):
				t.Errorf("modifyOtherKeys off at %d, on at %d, passthrough at %d: %q", off, on, query, out)
			case !inTmux && (on < 0 || off >= 0 && off < on):
				t.Errorf("modifyOtherKeys turned off outside tmux: %q", out)
			}
		})
	}
}

// armImageMsg makes [rawDA1Model] show an image.
type armImageMsg struct{}

// rawDA1Model can ask the terminal for its primary device attributes itself,
// as [Raw]'s docs show, before its view first shows an image. With wait, it
// shows the image once the answer came.
type rawDA1Model struct {
	ask, wait bool
	armed     bool
	support   chan ImageSupportMsg
}

func (m rawDA1Model) Init() Cmd {
	arm := func() Msg { return armImageMsg{} }
	switch {
	case !m.ask:
		return arm
	case m.wait:
		return Raw(ansi.RequestPrimaryDeviceAttributes)
	default:
		return Sequence(Raw(ansi.RequestPrimaryDeviceAttributes), arm)
	}
}

func (m rawDA1Model) Update(msg Msg) (Model, Cmd) {
	switch msg := msg.(type) {
	case armImageMsg:
		m.armed = true
	case uv.PrimaryDeviceAttributesEvent:
		m.armed = m.armed || m.wait
	case ImageSupportMsg:
		m.support <- msg
		return m, Quit
	}
	return m, nil
}

func (m rawDA1Model) View() View {
	if !m.armed {
		return NewView("")
	}
	return imageSupportModel{}.View()
}

// The check ends with the answer to its own DA1 request, not one the program
// sent before it, and right away when the terminal doesn't report its cell
// size.
func TestImageSupportOtherDA1(t *testing.T) {
	t.Parallel()
	const (
		kittyOK  = "\x1b_Gi=7577;OK\x1b\\"
		kittyVer = "\x1bP>|kitty(0.40.0)\x1b\\"
		kittyDA1 = "\x1b[?62;52c"
		cellSize = "\x1b[6;22;11t"
		sixelDA1 = "\x1b[?62;4;22c"
		tmuxDA1  = "\x1b[?1;2;4c"
	)
	for _, tt := range []struct {
		name         string
		env          []string
		ask          bool   // the program sends its own DA1 request first
		answer       string // the terminal answers it right away, and the program waits for it
		replies      string
		want         ImageProtocol
		cellW, cellH int
	}{
		// The program's request is answered first, as over a slow link,
		// where its answer is still on the way when the check starts.
		{"program DA1", []string{"TERM=xterm-kitty"}, true, "", kittyDA1 + kittyOK + kittyVer + cellSize + kittyDA1, ImageProtocolKitty, 11, 22},
		// tmux answers the program, then itself, then the terminal it runs
		// in answers through passthrough.
		{"tmux, program DA1", []string{"TERM=tmux-256color", "TMUX=/tmp/tmux"}, true, "",
			tmuxDA1 + "\x1bP>|tmux 3.5\x1b\\" + cellSize + tmuxDA1 + kittyOK + kittyVer + kittyDA1, ImageProtocolKitty, 11, 22},
		{"no cell size", []string{"TERM=foot"}, false, "", sixelDA1, ImageProtocolSixel, defaultCellWidth, defaultCellHeight},
		{"no cell size, program DA1", []string{"TERM=foot"}, true, "", sixelDA1 + sixelDA1, ImageProtocolSixel, defaultCellWidth, defaultCellHeight},
		{"no cell size, program DA1 answered", []string{"TERM=foot"}, true, sixelDA1, sixelDA1, ImageProtocolSixel, defaultCellWidth, defaultCellHeight},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pr, pw := io.Pipe()
			defer func() { _ = pw.Close() }()
			term := &imageTerminal{input: pw, replies: tt.replies, da1: tt.answer}
			m := rawDA1Model{ask: tt.ask, wait: tt.answer != "", support: make(chan ImageSupportMsg, 1)}
			p := NewProgram(m,
				WithContext(t.Context()),
				WithInput(pr),
				WithOutput(term),
				WithEnvironment(tt.env),
				WithColorProfile(colorprofile.TrueColor),
				WithWindowSize(10, 3),
				WithoutSignals(),
			)
			done := make(chan error, 1)
			start := time.Now()
			go func() {
				_, err := p.Run()
				done <- err
			}()

			select {
			case msg := <-m.support:
				if elapsed := time.Since(start); elapsed >= imageQueryTimeout {
					t.Errorf("the check waited %v, for its timeout", elapsed)
				}
				if msg.Protocol != tt.want || msg.CellWidth != tt.cellW || msg.CellHeight != tt.cellH {
					t.Errorf("support = %+v, want %s with %d×%d cells", msg, tt.want, tt.cellW, tt.cellH)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("no ImageSupportMsg; output %q", term.String())
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// With a protocol set, the terminal is only asked for its cell size.
func TestImageProtocolOption(t *testing.T) {
	t.Parallel()
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	term := &imageTerminal{input: pw, replies: "\x1b[6;20;10t\x1b[?62;22c"}
	m := imageSupportModel{support: make(chan ImageSupportMsg, 1)}
	p := NewProgram(m,
		WithContext(t.Context()),
		WithInput(pr),
		WithOutput(term),
		WithEnvironment([]string{"TERM=xterm-kitty"}),
		WithWindowSize(10, 3),
		WithoutSignals(),
		WithImageProtocol(ImageProtocolSixel),
	)
	go func() { _, _ = p.Run() }()
	select {
	case msg := <-m.support:
		if msg.Protocol != ImageProtocolSixel {
			t.Errorf("protocol = %s, want Sixel", msg.Protocol)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no ImageSupportMsg")
	}
	p.Wait()
	if out := term.String(); strings.Contains(out, "\x1b_G") {
		t.Errorf("queried Kitty graphics support: %q", out)
	}
}

// Without input the terminal can't answer, so images are drawn the way the
// environment suggests right away.
func TestImageSupportWithoutInput(t *testing.T) {
	t.Parallel()
	m := imageSupportModel{support: make(chan ImageSupportMsg, 1)}
	var out bytes.Buffer
	p := NewProgram(m,
		WithContext(t.Context()),
		WithInput(nil),
		WithOutput(&out),
		WithEnvironment([]string{"TERM=xterm-kitty"}),
		WithColorProfile(colorprofile.TrueColor),
		WithWindowSize(10, 3),
		WithoutSignals(),
	)
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-m.support:
		if msg.Protocol != ImageProtocolHalfBlocks {
			t.Errorf("protocol = %s, want HalfBlocks", msg.Protocol)
		}
	default:
		t.Fatal("no ImageSupportMsg")
	}
}

// Images go out in the same synchronized update as the text, except Sixel
// images inside tmux, which loses the ones that arrive during one.
func TestImagesSynchronizedOutput(t *testing.T) {
	t.Parallel()
	for _, tmux := range []bool{false, true} {
		it := newImageTest(t, ImageProtocolSixel, 10, 3)
		it.r.setImageCaps(imageCaps{protocol: ImageProtocolSixel, cellW: 2, cellH: 4, tmux: tmux})
		it.r.setSyncdUpdates(true)
		s := it.frame("draw", imageView(Image{Image: testPicture(4, 8), X: 2, Width: 2, Height: 2}))
		img, end := strings.Index(s, sixelSeq), strings.Index(s, "\x1b[?2026l")
		if img < 0 || end < 0 || (img < end) == tmux {
			t.Errorf("tmux %v: image at %d, end of the synchronized update at %d: %q", tmux, img, end, s)
		}
	}
}

// Inside tmux, Kitty images aren't uploaded again on a screen switch: the
// terminal stays on tmux's screen.
func TestImagesKittyTmuxScreenSwitch(t *testing.T) {
	t.Parallel()
	it := newImageTest(t, ImageProtocolKitty, 10, 3)
	it.r.setImageCaps(imageCaps{protocol: ImageProtocolKitty, cellW: 2, cellH: 4, tmux: true})
	v := imageView(Image{Image: testPicture(4, 8), X: 2, Width: 2, Height: 2})
	mustContain(t, "draw", it.frame("draw", v), "\x1bPtmux;\x1b\x1b_G")
	v.AltScreen = true
	s := it.frame("alt screen", v)
	mustContain(t, "alt screen", s, "\U0010EEEE")
	mustNotContain(t, "alt screen", s, kittyUploadSeq, kittyDeleteSeq)
}

// A Sixel image on the last row of the screen scrolls it, so Sixel images
// stay off that row: inline views get a spare row below them, and other
// images are cut off.
func TestImagesSixelLastRow(t *testing.T) {
	t.Parallel()
	img := Image{Image: testPicture(4, 8), Width: 2, Height: 4, Fit: FitStretch}

	it := newImageTest(t, ImageProtocolSixel, 10, 4)
	it.r.setImageCaps(imageCaps{protocol: ImageProtocolSixel, cellW: 2, cellH: 6})
	v := imageView(img)
	v.AltScreen = true
	mustContain(t, "alt screen", it.frame("alt screen", v), `"1;1;4;18`) // 3 of 4 rows

	it = newImageTest(t, ImageProtocolSixel, 10, 5)
	it.r.setImageCaps(imageCaps{protocol: ImageProtocolSixel, cellW: 2, cellH: 6})
	img.Y, img.Height = 1, 2
	mustContain(t, "inline", it.frame("inline", imageView(img)), `"1;1;4;12`) // all of it
	if h := it.r.cellbuf.Height(); h != 4 {
		t.Errorf("inline view is %d rows tall, want 3 and a spare row", h)
	}
}

// A Sixel image whose height isn't a multiple of six keeps its last, partial
// band of pixels.
func TestImagesSixelPartialBand(t *testing.T) {
	t.Parallel()
	img := Image{Image: testPicture(16, 17), Width: 2, Height: 1, Fit: FitStretch}

	it := newImageTest(t, ImageProtocolSixel, 10, 4)
	it.r.setImageCaps(imageCaps{protocol: ImageProtocolSixel, cellW: 8, cellH: 17})
	v := imageView(img)
	v.AltScreen = true
	mustContain(t, "one row", it.frame("one row", v), `"1;1;16;17`)
}

// An image is cut off at its clip, and scrolling it inside the clip moves its
// placeholders without sending the picture again.
func TestImagesClipRect(t *testing.T) {
	t.Parallel()
	pic := testPicture(4, 8)
	clip := &image.Rectangle{Min: image.Pt(2, 1), Max: image.Pt(4, 3)}
	it := newImageTest(t, ImageProtocolKitty, 10, 3)

	s := it.frame("half in the clip", imageView(Image{Image: pic, X: 2, Y: 0, Width: 2, Height: 2, Clip: clip}))
	mustContain(t, "half in the clip", s, kittyUploadSeq)
	if c := it.r.cellbuf.CellAt(2, 0); c.Content != "c" {
		t.Errorf("cell above the clip = %q, want %q", c.Content, "c")
	}
	// The visible row is the image's second row.
	if got, want := it.r.cellbuf.CellAt(2, 1).Content, string([]rune{'\U0010EEEE', '\u030D', '\u0305', '\u030D'}); got != want {
		t.Errorf("first visible cell = %q, want %q", got, want)
	}

	s = it.frame("scrolled", imageView(Image{Image: pic, X: 2, Y: 1, Width: 2, Height: 2, Clip: clip}))
	mustContain(t, "scrolled", s, "\U0010EEEE")
	mustNotContain(t, "scrolled", s, kittyUploadSeq, kittyDeleteSeq)

	// An empty clip, like the intersection of rectangles that don't
	// overlap, hides the image.
	empty := clip.Intersect(image.Rect(5, 5, 9, 9))
	it.frame("hidden", imageView(Image{Image: pic, X: 2, Y: 1, Width: 2, Height: 2, Clip: &empty}))
	if c := it.r.cellbuf.CellAt(2, 1); c.Content != "k" {
		t.Errorf("cell of a hidden image = %q, want %q", c.Content, "k")
	}

	// The renderer keeps its own copy of the clip.
	v := imageView(Image{Image: pic, X: 2, Y: 1, Width: 2, Height: 2, Clip: clip})
	it.frame("shown", v)
	*clip = image.Rect(0, 0, 0, 0)
	mustContain(t, "clip changed in place", it.frame("clip changed in place", v), "jklm")
	it.golden()
}

// Scrolling a picture behind a fixed clip changes the visible pixels even
// when the image covers exactly the same cells.
func TestImagesScrollBehindClip(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		protocol ImageProtocol
		seq      string
	}{
		{ImageProtocolSixel, sixelSeq},
		{ImageProtocolITerm2, iterm2Seq},
	} {
		t.Run(tt.protocol.String(), func(t *testing.T) {
			t.Parallel()
			it := newImageTest(t, tt.protocol, 10, 3)
			clip := image.Rect(1, 0, 3, 2)
			img := Image{Image: testPicture(8, 16), Width: 4, Height: 4, Clip: &clip}
			mustContain(t, "draw", it.frame("draw", imageView(img)), tt.seq)

			img.Y--
			mustContain(t, "scroll up", it.frame("scroll up", imageView(img)), tt.seq)
			img.X--
			mustContain(t, "scroll left", it.frame("scroll left", imageView(img)), tt.seq)
			v := imageView(img)
			v.Content += "!"
			mustNotContain(t, "only text changed", it.frame("only text changed", v), tt.seq)
		})
	}
}

// Images with the same picture and box share one upload, so a picture cut
// into pieces around other content is sent once.
func TestImagesSharedPicture(t *testing.T) {
	t.Parallel()
	pic := testPicture(4, 8)
	piece := func(clip image.Rectangle) Image {
		return Image{Image: pic, X: 2, Width: 4, Height: 3, Fit: FitStretch, Clip: &clip}
	}
	left, right := image.Rect(2, 0, 3, 3), image.Rect(5, 0, 6, 3)
	it := newImageTest(t, ImageProtocolKitty, 10, 3)

	s := it.frame("two pieces", imageView(piece(left), piece(right)))
	if n := strings.Count(s, kittyUploadSeq); n != 1 {
		t.Errorf("two pieces: %d uploads, want 1", n)
	}
	if c := it.r.cellbuf.CellAt(3, 0); c.Content != "d" {
		t.Errorf("cell between the pieces = %q, want %q", c.Content, "d")
	}

	s = it.frame("one piece", imageView(piece(right)))
	mustNotContain(t, "one piece", s, kittyUploadSeq, kittyDeleteSeq)

	s = it.frame("none", imageView())
	if n := strings.Count(s, kittyDeleteSeq); n != 1 {
		t.Errorf("none: %d deletes, want 1", n)
	}
	it.golden()

	// With Sixel, each piece is drawn.
	it = newImageTest(t, ImageProtocolSixel, 10, 3)
	if n := strings.Count(it.frame("sixel", imageView(piece(left), piece(right))), sixelSeq); n != 2 {
		t.Errorf("sixel: drew %d pieces, want 2", n)
	}
}

// valueImage is a picture used by value whose type can't be compared.
type valueImage struct{ pix []uint8 }

func (valueImage) ColorModel() color.Model { return color.NRGBAModel }
func (valueImage) Bounds() image.Rectangle { return image.Rect(0, 0, 4, 8) }
func (valueImage) At(int, int) color.Color { return color.NRGBA{A: 0xff} }

// wrappedImage is a picture of a type that can be compared, as long as the
// picture it holds can be too.
type wrappedImage struct{ image.Image }

// Pictures that can't be compared are never the same, even inside a type
// that can be, and comparing them doesn't panic.
func TestSameImage(t *testing.T) {
	t.Parallel()
	pic := testPicture(2, 2)
	for _, tt := range []struct {
		name string
		a, b image.Image
		want bool
	}{
		{"same picture", pic, pic, true},
		{"same pixels", pic, testPicture(2, 2), false},
		{"no pictures", nil, nil, true},
		{"one picture", pic, nil, false},
		{"uncomparable", valueImage{}, valueImage{}, false},
		{"wrapped picture", wrappedImage{pic}, wrappedImage{pic}, true},
		{"wrapped uncomparable", wrappedImage{valueImage{}}, wrappedImage{valueImage{}}, false},
	} {
		if got := sameImage(tt.a, tt.b); got != tt.want {
			t.Errorf("%s: sameImage = %v, want %v", tt.name, got, tt.want)
		}
	}

	// The renderer compares each frame's pictures with the last frame's.
	it := newImageTest(t, ImageProtocolSixel, 10, 3)
	for range 2 {
		s := it.frame("wrapped uncomparable", imageView(Image{Image: wrappedImage{valueImage{}}, Width: 2, Height: 2}))
		mustContain(t, "wrapped uncomparable", s, sixelSeq)
	}
}

// The background of the text under an image shows through its transparent
// parts, and is what's left when the image goes away.
func TestImagesKeepBackground(t *testing.T) {
	t.Parallel()
	pic := image.NewNRGBA(image.Rect(0, 0, 2, 2)) // transparent
	bg := color.RGBA{R: 0x11, G: 0x22, B: 0x33, A: 0xff}
	panel := func(images ...Image) View {
		row := "\x1b[48;2;17;34;51m    \x1b[m"
		v := NewView(row + "\n" + row)
		v.Images = images
		return v
	}
	img := Image{Image: pic, X: 1, Width: 2, Height: 2}
	for _, protocol := range []ImageProtocol{ImageProtocolHalfBlocks, ImageProtocolKitty, ImageProtocolSixel, ImageProtocolITerm2} {
		t.Run(protocol.String(), func(t *testing.T) {
			t.Parallel()
			it := newImageTest(t, protocol, 10, 3)
			it.frame("draw", panel(img))
			for y := range 2 {
				for x := 1; x < 3; x++ {
					if c := it.r.cellbuf.CellAt(x, y); !colorEqual(c.Style.Bg, bg) {
						t.Errorf("cell %d,%d has background %v, want %v", x, y, c.Style.Bg, bg)
					}
				}
			}
			if protocol == ImageProtocolSixel || protocol == ImageProtocolITerm2 {
				// Drawn again over cells that keep their background.
				v := panel(img)
				v.Images[0].X = 2
				mustContain(t, "move", it.frame("move", v), "\x1b[48;2;17;34;51m\x1b[")
			}
			mustContain(t, "close", it.close("close"), "\x1b[48;2;17;34;51m\x1b[")
		})
	}
}

// The hyperlink of the text under an image stays on its cells, so the image
// can be clicked like the text in terminals that keep links under pictures.
func TestImagesKeepLink(t *testing.T) {
	t.Parallel()
	pic := testPicture(4, 8)
	link := uv.Link{URL: "https://example.com"}
	view := func(images ...Image) View {
		row := ansi.SetHyperlink(link.URL) + "    " + ansi.ResetHyperlink()
		v := NewView(row + "\n" + row)
		v.Images = images
		return v
	}
	img := Image{Image: pic, X: 1, Width: 2, Height: 2}
	for _, protocol := range []ImageProtocol{ImageProtocolHalfBlocks, ImageProtocolKitty, ImageProtocolSixel, ImageProtocolITerm2} {
		t.Run(protocol.String(), func(t *testing.T) {
			t.Parallel()
			it := newImageTest(t, protocol, 10, 3)
			it.frame("draw", view(img))
			for y := range 2 {
				for x := 1; x < 3; x++ {
					if c := it.r.cellbuf.CellAt(x, y); c.Link != link {
						t.Errorf("cell %d,%d has link %q, want %q", x, y, c.Link.URL, link.URL)
					}
				}
			}
			if protocol == ImageProtocolSixel || protocol == ImageProtocolITerm2 {
				// Clearing the cells before drawing again keeps the link.
				v := view(img)
				v.Images[0].X = 2
				s := it.frame("move", v)
				mustContain(t, "move", s, ansi.SetHyperlink(link.URL))
				mustNotContain(t, "move", s, ansi.EraseCharacter(2))
			}
		})
	}
}

// Erasing a linked image that touches the right edge leaves the text beside it.
func TestImagesKeepTextBesideLink(t *testing.T) {
	t.Parallel()
	for _, alt := range []bool{false, true} {
		const w, h = 10, 8
		em := newTestEmulator(w, h)
		r := newCursedRenderer(em, []string{"TERM=xterm-256color"}, w, h)
		r.setImageCaps(imageCaps{protocol: ImageProtocolITerm2, cellW: 2, cellH: 4})
		r.start()
		row := "abcdef" + ansi.SetHyperlink("https://example.com") + "    " + ansi.ResetHyperlink() + "\n"
		for i, y := range []int{0, 1, 0, 2} {
			v := NewView(strings.Repeat(row, 4) + "end")
			v.AltScreen = alt
			v.Images = []Image{{Image: testPicture(8, 8), X: 6, Y: y, Width: 4, Height: 2}}
			r.render(v)
			if _, err := r.flush(false); err != nil {
				t.Fatal(err)
			}
			for y, want := range []string{"abcdef", "abcdef", "abcdef", "abcdef", "end"} {
				if got := strings.TrimRight(emulatorRow(em, y), " "); got != want {
					t.Errorf("alt screen %v, frame %d, row %d: got %q, want %q", alt, i, y, got, want)
				}
			}
		}
	}
}

// A Key recognizes a picture instead of its value.
func TestImagesKey(t *testing.T) {
	t.Parallel()
	sheet := testPicture(8, 8)
	frame := func(x int, key string) View {
		return imageView(Image{Image: sheet.SubImage(image.Rect(x, 0, x+4, 8)), Key: key, X: 2, Width: 2, Height: 2})
	}
	it := newImageTest(t, ImageProtocolKitty, 10, 3)
	mustContain(t, "draw", it.frame("draw", frame(0, "a")), kittyUploadSeq)
	if s := it.frame("new value, same key", frame(0, "a")); s != "" {
		t.Errorf("new value, same key: wrote %q", s)
	}
	s := it.frame("new key", frame(4, "b"))
	mustContain(t, "new key", s, kittyUploadSeq, kittyDeleteSeq)

	// Without a key, a new value is a new picture.
	it = newImageTest(t, ImageProtocolKitty, 10, 3)
	it.frame("draw", frame(0, ""))
	mustContain(t, "new value", it.frame("new value", frame(0, "")), kittyUploadSeq)
}

type cellSizeModel struct {
	support chan ImageSupportMsg
	n       int
}

func (m cellSizeModel) Init() Cmd { return RequestImageSupport }

func (m cellSizeModel) Update(msg Msg) (Model, Cmd) {
	if msg, ok := msg.(ImageSupportMsg); ok {
		m.support <- msg
		m.n++
		if m.n == 1 {
			// The font got bigger.
			return m, func() Msg { return WindowSizeMsg{Width: 8, Height: 2} }
		}
		return m, Quit
	}
	return m, nil
}

func (m cellSizeModel) View() View { return NewView("") }

// The cell size is sent again when it changes.
func TestImageSupportCellSizeChange(t *testing.T) {
	t.Parallel()
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	term := &imageTerminal{input: pw, replies: "\x1b[6;20;10t\x1b[?62;22c", later: []string{"\x1b[6;25;12t"}}
	m := cellSizeModel{support: make(chan ImageSupportMsg, 2)}
	p := NewProgram(m,
		WithContext(t.Context()),
		WithInput(pr),
		WithOutput(term),
		WithEnvironment([]string{"TERM=xterm-256color"}),
		WithWindowSize(10, 3),
		WithoutSignals(),
	)
	go func() { _, _ = p.Run() }()
	for _, want := range []ImageSupportMsg{
		{Protocol: ImageProtocolHalfBlocks, CellWidth: 10, CellHeight: 20},
		{Protocol: ImageProtocolHalfBlocks, CellWidth: 12, CellHeight: 25},
	} {
		select {
		case got := <-m.support:
			if got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %+v; output %q", want, term.String())
		}
	}
	p.Wait()
}

// A natural-size image keeps its size as it scrolls.
func TestImagesNaturalSizeScroll(t *testing.T) {
	t.Parallel()
	pic := testPicture(40, 160) // 20×40 cells of 2×4 pixels
	it := newImageTest(t, ImageProtocolKitty, 10, 3)
	mustContain(t, "top", it.frame("top", imageView(Image{Image: pic})), kittyUploadSeq, "c=2,r=3")
	for y := -1; y >= -5; y-- {
		s := it.frame(fmt.Sprintf("scrolled %d", y), imageView(Image{Image: pic, Y: y}))
		mustNotContain(t, "scrolled", s, kittyUploadSeq)
	}
}

// Adding a piece of a picture doesn't redraw the pieces that stay where they
// are.
func TestImagesAddPiece(t *testing.T) {
	t.Parallel()
	pic := testPicture(4, 8)
	piece := func(clip image.Rectangle) Image {
		return Image{Image: pic, X: 2, Width: 2, Height: 3, Fit: FitStretch, Clip: &clip}
	}
	// One row each, so text changes on one row don't touch the others.
	a, b, c := image.Rect(0, 0, 10, 1), image.Rect(0, 1, 10, 2), image.Rect(0, 2, 10, 3)
	it := newImageTest(t, ImageProtocolSixel, 10, 4)
	it.r.setImageCaps(imageCaps{protocol: ImageProtocolSixel, cellW: 2, cellH: 6})
	it.frame("two pieces", imageView(piece(b), piece(c)))
	if n := strings.Count(it.frame("a third in front", imageView(piece(a), piece(b), piece(c))), sixelSeq); n != 1 {
		t.Errorf("a third in front: drew %d pieces, want 1", n)
	}
}

// ImageSize gives the box Bubble Tea draws, with the same rounding.
func TestImageSupportImageSize(t *testing.T) {
	t.Parallel()
	pic := testPicture(100, 77)
	msg := ImageSupportMsg{CellWidth: 10, CellHeight: 20}
	for _, tt := range []struct {
		w, h, cols, rows int
	}{
		{30, 0, 30, 12}, // 11.55 rows, rounded
		{0, 12, 31, 12},
		{0, 0, 10, 4},
		{7, 3, 7, 3},
	} {
		cols, rows := msg.ImageSize(pic, tt.w, tt.h)
		if cols != tt.cols || rows != tt.rows {
			t.Errorf("ImageSize(%d, %d) = %d×%d, want %d×%d", tt.w, tt.h, cols, rows, tt.cols, tt.rows)
		}
		if tt.w == 0 && tt.h == 0 {
			continue
		}
		wc, wr := imageBox(Image{Image: pic, Width: tt.w, Height: tt.h}, 10, 20, 80, 24)
		if cols != wc || rows != wr {
			t.Errorf("ImageSize(%d, %d) = %d×%d, the renderer draws %d×%d", tt.w, tt.h, cols, rows, wc, wr)
		}
	}
	if cols, rows := (ImageSupportMsg{}).ImageSize(pic, 30, 0); cols != 30 || rows != 12 {
		t.Errorf("zero message: %d×%d, want the default cell size's 30×12", cols, rows)
	}
}

// Partly transparent pixels are blended into the background under them, when
// it's known.
func TestImagesBlendBackground(t *testing.T) {
	t.Parallel()
	halfRed := color.NRGBA{R: 0xff, A: 0x80}
	blue := color.RGBA{B: 0xff, A: 0xff}
	if got, want := blendOver(halfRed, blue), (color.NRGBA{R: 0x80, B: 0x7f, A: 0xff}); got != want {
		t.Errorf("blendOver = %v, want %v", got, want)
	}

	c := halfBlockCell(halfRed, color.NRGBA{}, blue)
	if c.Content != "▀" || !colorEqual(c.Style.Fg, color.NRGBA{R: 0x80, B: 0x7f, A: 0xff}) || !colorEqual(c.Style.Bg, color.NRGBA{B: 0xff, A: 0xff}) {
		t.Errorf("half block over blue = %q fg %v bg %v", c.Content, c.Style.Fg, c.Style.Bg)
	}
	if c := halfBlockCell(color.NRGBA{}, color.NRGBA{}, blue); c.Content != " " || !colorEqual(c.Style.Bg, blue) {
		t.Errorf("transparent half block over blue = %q bg %v", c.Content, c.Style.Bg)
	}

	// A Sixel image is encoded again when the background under it changes.
	pic := image.NewNRGBA(image.Rect(0, 0, 2, 4))
	for i := range pic.Pix {
		pic.Pix[i] = 0x80
	}
	panel := func(bg string) View {
		row := "\x1b[48;2;" + bg + "m    \x1b[m"
		v := NewView(row + "\n" + row)
		v.Images = []Image{{Image: pic, X: 1, Width: 1, Height: 1, Fit: FitStretch}}
		return v
	}
	it := newImageTest(t, ImageProtocolSixel, 10, 3)
	it.r.setImageCaps(imageCaps{protocol: ImageProtocolSixel, cellW: 2, cellH: 6})
	first := it.frame("blue", panel("0;0;255"))
	second := it.frame("red", panel("255;0;0"))
	seq := func(s string) string { return s[strings.Index(s, sixelSeq):] }
	if !strings.Contains(first, sixelSeq) || !strings.Contains(second, sixelSeq) || seq(first) == seq(second) {
		t.Errorf("not encoded again over a new background:\n%q\n%q", first, second)
	}
}

// The same picture in several places is encoded once.
func TestImagesSharedSequence(t *testing.T) {
	t.Parallel()
	icon := testPicture(2, 6)
	var imgs []Image
	for y := range 3 {
		imgs = append(imgs, Image{Image: icon, X: 0, Y: y, Width: 1, Height: 1, Fit: FitStretch})
	}
	it := newImageTest(t, ImageProtocolSixel, 10, 4)
	it.r.setImageCaps(imageCaps{protocol: ImageProtocolSixel, cellW: 2, cellH: 6})
	if n := strings.Count(it.frame("three icons", imageView(imgs...)), sixelSeq); n != 3 {
		t.Fatalf("three icons: drew %d, want 3", n)
	}
	p := it.r.images[0].picture
	for _, e := range it.r.images {
		if e.picture != p {
			t.Fatal("the icons don't share a picture")
		}
	}
	if len(p.seqs) != 1 {
		t.Errorf("encoded %d sequences, want 1", len(p.seqs))
	}

	// Sequences no image uses anymore are dropped: on a new background, the
	// icons are encoded again, once.
	v := NewView("\x1b[48;2;255;0;0m \x1b[m\n\x1b[48;2;255;0;0m \x1b[m\n\x1b[48;2;255;0;0m \x1b[m")
	v.Images = imgs
	it.frame("red", v)
	if p := it.r.images[0].picture; len(p.seqs) != 1 {
		t.Errorf("on a new background: %d sequences, want 1", len(p.seqs))
	}
}

// TestImagesAltScreenRows checks images on the alt screen, where only the
// rows whose text changed are drawn again: the rows an image covered still
// get their text back when it goes, and a picture with see-through parts
// keeps its colors from one frame to the next.
func TestImagesAltScreenRows(t *testing.T) {
	t.Parallel()
	for _, protocol := range []ImageProtocol{ImageProtocolHalfBlocks, ImageProtocolKitty, ImageProtocolSixel, ImageProtocolITerm2} {
		t.Run(protocol.String(), func(t *testing.T) {
			t.Parallel()
			pic := testPicture(4, 8)
			pic.SetNRGBA(0, 0, color.NRGBA{R: 0xff, A: 0x40})
			it := newImageTest(t, protocol, 10, 3)
			view := func(images ...Image) View {
				v := imageView(images...)
				v.AltScreen = true
				return v
			}
			shown := view(Image{Image: pic, X: 1, Width: 2, Height: 2})

			it.frame("first", view())
			it.frame("image", shown)
			first := it.r.cellbuf.CellAt(1, 0).Clone()
			it.frame("image again", shown)
			if got := it.r.cellbuf.CellAt(1, 0); !got.Equal(first) {
				t.Errorf("image cell changed between equal frames: %+v, then %+v", first, got)
			}

			it.frame("gone", view())
			for y, want := range []string{"bc", "jk"} {
				for x := range 2 {
					if got := it.r.cellbuf.CellAt(1+x, y).Content; got != string(want[x]) {
						t.Errorf("cell %d,%d = %q after the image went, want %q", 1+x, y, got, string(want[x]))
					}
				}
			}
		})
	}
}

// Inside tmux, modifyOtherKeys is off from before the image check's queries
// until the check ends, even when a frame is drawn in between, and the next
// frame turns it back on whether or not the check changed how images are
// drawn.
func TestImageCheckHoldsModifyOtherKeys(t *testing.T) {
	t.Parallel()
	env := []string{"TERM=tmux-256color", "TMUX=/tmp/tmux"}
	var out bytes.Buffer
	p := NewProgram(imageSupportModel{},
		WithContext(t.Context()),
		WithInput(&bytes.Buffer{}),
		WithOutput(&out),
		WithEnvironment(env),
		WithColorProfile(colorprofile.TrueColor),
		WithWindowSize(10, 3),
	)
	r := newCursedRenderer(&out, env, 10, 3)
	r.setColorProfile(colorprofile.TrueColor)
	p.renderer = r
	r.start()
	// The check ends without answers, which keeps images as they're drawn.
	r.setImageCaps(imageCaps{protocol: ImageProtocolHalfBlocks, tmux: true})

	// The first frame is drawn while tmux is asked about passthrough.
	p.render(imageSupportModel{})
	p.flushFrame()
	mustNotContain(t, "first frame", out.String(), "\x1bPtmux;")
	out.Reset()

	answerTmuxProbe(t, p, true)
	r.render(NewView("in between"))
	p.flushFrame()
	s := out.String()
	out.Reset()
	if off, query := strings.Index(s, ansi.ResetModifyOtherKeys), strings.Index(s, "\x1bPtmux;"); off < 0 || off > query {
		t.Errorf("modifyOtherKeys off at %d, passthrough at %d: %q", off, query, s)
	}
	mustContain(t, "frame in between", s, "in between")
	mustNotContain(t, "frame in between", s, ansi.SetModifyOtherKeys2)

	p.finishImageQuery()
	p.flushFrame()
	mustContain(t, "after the check", out.String(), ansi.SetModifyOtherKeys2)
}

// Answers of the terminal tmux runs in that come after the check ended
// change how images are drawn, except DA1 answers, which can't be told from
// tmux's answers to the program's own, and aren't taken for them either.
func TestImageSupportLateAnswers(t *testing.T) {
	t.Parallel()
	p := NewProgram(imageSupportModel{},
		WithContext(t.Context()),
		WithInput(&bytes.Buffer{}),
		WithOutput(io.Discard),
		WithEnvironment([]string{"TERM=tmux-256color", "TMUX=/tmp/tmux"}),
		WithColorProfile(colorprofile.TrueColor),
	)
	p.startImageQuery(false)
	answerTmuxProbe(t, p, true)
	p.imageReply(uv.PrimaryDeviceAttributesEvent{1, 2, 4}) // tmux
	p.finishImageQuery()                                   // the timeout
	if got := p.imgQuery.protocol; got != ImageProtocolHalfBlocks {
		t.Fatalf("protocol %s before the terminal tmux runs in answered", got)
	}
	pending := func(program, check int64) {
		t.Helper()
		if n, m := p.da1Pending.Load(), p.da1Owed.Load(); n != program || m != check {
			t.Fatalf("DA1 answers pending: %d for the program, %d for the check; want %d and %d", n, m, program, check)
		}
	}
	pending(0, 1)

	p.noteDA1Requests(ansi.RequestPrimaryDeviceAttributes) // the program's
	pending(1, 1)
	p.imageReply(uv.KittyGraphicsEvent{Options: kitty.Options{ID: kittyQueryID}, Payload: []byte("OK")})
	p.imageReply(TerminalVersionMsg{Name: "kitty(0.40.0)"})
	if got := p.imgQuery.protocol; got != ImageProtocolKitty {
		t.Fatalf("protocol %s once kitty answered", got)
	}
	p.imageReply(uv.PrimaryDeviceAttributesEvent{62, 4}) // kitty, late
	if got := p.imgQuery.protocol; got != ImageProtocolKitty {
		t.Fatalf("protocol %s after a late DA1 answer", got)
	}
	pending(0, 1)
	p.imageReply(uv.PrimaryDeviceAttributesEvent{1, 2, 4}) // tmux, to the program
	pending(0, 0)
}

// Late Kitty and name answers only update the protocol when the check ended
// before all expected DA1 answers arrived (timed out). Once a terminal layer
// such as Windows ConPTY answers DA1 and ends the check, forwarded answers that
// arrive afterward must not override it (#1934).
func TestImageSupportLateAnswersIgnoredAfterDA1(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		timeout bool
		reply   func(*Program)
		want    ImageProtocol
	}{
		{
			name: "late WezTerm XTVERSION after DA1 is ignored",
			reply: func(p *Program) {
				p.imageReply(TerminalVersionMsg{Name: "WezTerm 20240203"})
			},
			want: ImageProtocolHalfBlocks,
		},
		{
			name: "late Kitty OK and XTVERSION after DA1 are ignored",
			reply: func(p *Program) {
				p.imageReply(uv.KittyGraphicsEvent{Options: kitty.Options{ID: kittyQueryID}, Payload: []byte("OK")})
				p.imageReply(TerminalVersionMsg{Name: "kitty(0.40.0)"})
			},
			want: ImageProtocolHalfBlocks,
		},
		{
			name:    "late WezTerm XTVERSION after timeout upgrades",
			timeout: true,
			reply: func(p *Program) {
				p.imageReply(TerminalVersionMsg{Name: "WezTerm 20240203"})
			},
			want: ImageProtocolITerm2,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := NewProgram(imageSupportModel{},
				WithContext(t.Context()),
				WithInput(&bytes.Buffer{}),
				WithOutput(io.Discard),
				WithEnvironment([]string{"TERM=xterm-256color"}),
				WithColorProfile(colorprofile.TrueColor),
			)
			p.startImageQuery(false)
			if tt.timeout {
				p.finishImageQuery()
			} else {
				p.imageReply(uv.PrimaryDeviceAttributesEvent{62, 22})
			}
			if got := p.imgQuery.protocol; got != ImageProtocolHalfBlocks {
				t.Fatalf("initial protocol = %s, want %s", got, ImageProtocolHalfBlocks)
			}
			tt.reply(p)
			if got := p.imgQuery.protocol; got != tt.want {
				t.Fatalf("protocol after late answer = %s, want %s", got, tt.want)
			}
		})
	}
}

// answerTmuxProbe hands the image check what tmux said of passthrough, as
// the event loop does.
func answerTmuxProbe(t *testing.T, p *Program, allowed bool) {
	t.Helper()
	select {
	case msg := <-p.msgs:
		if _, ok := msg.(imagePassthroughMsg); !ok {
			t.Fatalf("got %#v, want tmux's answer", msg)
		}
		p.imagePassthrough(imagePassthroughMsg{allowed: allowed})
	case <-time.After(5 * time.Second):
		t.Fatal("tmux wasn't asked")
	}
}

func TestImageSupportDA1WhileProbingTmux(t *testing.T) {
	t.Parallel()
	p := NewProgram(imageSupportModel{},
		WithContext(t.Context()),
		WithInput(&bytes.Buffer{}),
		WithOutput(io.Discard),
		WithEnvironment([]string{"TERM=tmux-256color", "TMUX=/tmp/tmux"}),
		WithColorProfile(colorprofile.TrueColor),
	)
	p.tmuxPassthrough = func(uv.Environ) (bool, bool) { return true, true }

	p.noteDA1Requests(ansi.RequestPrimaryDeviceAttributes)
	p.startImageQuery(false)
	p.imageReply(uv.PrimaryDeviceAttributesEvent{1, 2, 4})
	if q := &p.imgQuery; q.state != imageQueryRunning || q.da1 != 0 {
		t.Fatalf("image query state = %v, DA1 replies = %d before sending queries", q.state, q.da1)
	}
	if pending := p.da1Pending.Load(); pending != 0 {
		t.Fatalf("program DA1 replies pending = %d, want 0", pending)
	}

	answerTmuxProbe(t, p, true)
	p.imageReply(uv.KittyGraphicsEvent{Options: kitty.Options{ID: kittyQueryID}, Payload: []byte("OK")})
	p.imageReply(TerminalVersionMsg{Name: "kitty(0.40.0)"})
	p.imageReply(uv.PrimaryDeviceAttributesEvent{1, 2, 4}) // tmux
	p.imageReply(uv.PrimaryDeviceAttributesEvent{62, 52})  // kitty
	if got := p.imgQuery.protocol; got != ImageProtocolKitty {
		t.Fatalf("protocol = %s, want %s", got, ImageProtocolKitty)
	}
}

// The event loop doesn't wait for tmux to say whether it allows passthrough.
func TestImageCheckAsksTmuxAside(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	p := NewProgram(imageSupportModel{},
		WithContext(t.Context()),
		WithInput(&bytes.Buffer{}),
		WithOutput(&out),
		WithEnvironment([]string{"TERM=tmux-256color", "TMUX=/tmp/tmux"}),
	)
	release := make(chan struct{})
	p.tmuxPassthrough = func(uv.Environ) (bool, bool) {
		<-release
		return false, true
	}
	started := make(chan struct{})
	go func() {
		p.startImageQuery(false)
		close(started)
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("the check waited for tmux")
	}
	close(release)
	answerTmuxProbe(t, p, false)
	_ = p.flush()
	if s := out.String(); !strings.Contains(s, ansi.RequestPrimaryDeviceAttributes) || strings.Contains(s, "\x1bPtmux;") {
		t.Fatalf("the check's queries, none through passthrough: %q", s)
	}
}

// tmux tells whether the pane allows passthrough, and nothing when it can't
// be asked.
func TestTmuxPassthrough(t *testing.T) {
	t.Parallel()
	if _, known := tmuxPassthrough(uv.Environ{"TMUX=" + t.TempDir() + "/none,1,0"}); known {
		t.Fatal("known without tmux")
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	dir, err := os.MkdirTemp("", "tmux") // short: sockets have a length limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := dir + "/s"
	tmux := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("tmux", append([]string{"-S", socket, "-f", os.DevNull}, args...)...).Output()
		if err != nil {
			t.Skipf("tmux %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	tmux("new-session", "-d", "-x", "10", "-y", "5")
	t.Cleanup(func() { _ = exec.Command("tmux", "-S", socket, "kill-server").Run() })
	pane := tmux("display", "-p", "#{pane_id}")
	env := uv.Environ{"TMUX=" + socket + ",1,0", "TMUX_PANE=" + pane}
	for _, v := range []string{"off", "on", "all"} {
		tmux("set", "-p", "-t", pane, "allow-passthrough", v)
		if allowed, known := tmuxPassthrough(env); allowed != (v != "off") || !known {
			t.Errorf("%s: allowed %v, known %v", v, allowed, known)
		}
		// A program for another machine, as over SSH, doesn't ask this tmux.
		if p := NewProgram(nil, WithEnvironment(env)); v == "off" && !p.passthrough() {
			t.Error("asked the tmux of another machine")
		}
	}
}

type imageRerunModel struct {
	init    Cmd
	support []ImageSupportMsg
}

func (m *imageRerunModel) Init() Cmd { return m.init }

func (m *imageRerunModel) Update(msg Msg) (Model, Cmd) {
	if s, ok := msg.(ImageSupportMsg); ok {
		m.support = append(m.support, s)
	}
	return m, nil
}

func (*imageRerunModel) View() View { return NewView("") }

// An image support timeout started during an earlier Run must be stopped when
// that run exits and must never leak into a later Run.
func TestImageQueryTimeoutDoesNotLeakAcrossRuns(t *testing.T) {
	t.Parallel()

	t.Run("idle second run", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			m := &imageRerunModel{
				init: Sequence(RequestImageSupport, Quit),
			}
			p := NewProgram(m,
				WithInput(&bytes.Buffer{}),
				WithOutput(io.Discard),
				WithEnvironment([]string{"TERM=xterm-256color"}),
				WithColorProfile(colorprofile.TrueColor),
				WithoutSignalHandler(),
			)
			if _, err := p.Run(); err != nil {
				t.Fatalf("first Run failed: %v", err)
			}

			// Second run never requests image support; wait past the first
			// run's timeout and verify no stale timeout corrupts its state.
			m.support = nil
			m.init = Tick(imageQueryTimeout+100*time.Millisecond, func(time.Time) Msg { return QuitMsg{} })
			if _, err := p.Run(); err != nil {
				t.Fatalf("second Run failed: %v", err)
			}
			if len(m.support) != 0 {
				t.Fatalf("second Run got unexpected ImageSupportMsg: %+v", m.support)
			}
			if p.imgQuery.state != imageQueryIdle {
				t.Fatalf("second Run imgQuery.state = %v, want imageQueryIdle", p.imgQuery.state)
			}
		})
	})

	t.Run("active second run", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			m := &imageRerunModel{
				init: Sequence(RequestImageSupport, Quit),
			}
			p := NewProgram(m,
				WithInput(&bytes.Buffer{}),
				WithOutput(io.Discard),
				WithEnvironment([]string{"TERM=xterm-256color"}),
				WithColorProfile(colorprofile.TrueColor),
				WithoutSignalHandler(),
			)
			if _, err := p.Run(); err != nil {
				t.Fatalf("first Run failed: %v", err)
			}

			// Start the second run halfway through the first run's timeout
			// window so the first run's timer, if unstopped, fires before the
			// second run's terminal replies arrive.
			time.Sleep(imageQueryTimeout / 2)
			m.support = nil
			m.init = RequestImageSupport
			done := make(chan error, 1)
			go func() {
				_, err := p.Run()
				done <- err
			}()
			synctest.Wait()

			// Advance past the first run's timeout, still within the second
			// run's own timeout window, then answer DA1 with Sixel support.
			// A stale timeout would have ended the second run's check early
			// with HalfBlocks and caused the Sixel DA1 reply to be ignored.
			time.Sleep(imageQueryTimeout/2 + 100*time.Millisecond)
			p.Send(uv.PrimaryDeviceAttributesEvent{62, 4})
			synctest.Wait()
			p.Quit()

			if err := <-done; err != nil {
				t.Fatalf("second Run failed: %v", err)
			}
			if len(m.support) != 1 || m.support[0].Protocol != ImageProtocolSixel {
				t.Fatalf("second Run ImageSupportMsg = %+v, want single Sixel result", m.support)
			}
		})
	})
}

// A slow tmux passthrough probe from an earlier Run must not feed its result
// into a subsequent Run.
func TestImagePassthroughDoesNotLeakAcrossRuns(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var out safeBuffer
		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		secondStarted := make(chan struct{})
		releaseSecond := make(chan struct{})

		var mu sync.Mutex
		calls := 0
		m := &imageRerunModel{init: RequestImageSupport}
		p := NewProgram(m,
			WithInput(&bytes.Buffer{}),
			WithOutput(&out),
			WithEnvironment([]string{"TERM=tmux-256color", "TMUX=/tmp/tmux"}),
			WithColorProfile(colorprofile.TrueColor),
			WithoutSignalHandler(),
		)
		p.tmuxPassthrough = func(uv.Environ) (bool, bool) {
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			if n == 1 {
				close(firstStarted)
				<-releaseFirst
				return false, true
			}
			close(secondStarted)
			<-releaseSecond
			return true, true
		}

		// Run 1 starts the tmux probe and quits before the probe returns.
		run1Done := make(chan error, 1)
		go func() {
			_, err := p.Run()
			run1Done <- err
		}()
		<-firstStarted
		synctest.Wait()
		p.Quit()
		if err := <-run1Done; err != nil {
			t.Fatalf("first Run failed: %v", err)
		}

		// Run 2 starts its own tmux probe.
		mark := out.Len()
		run2Done := make(chan error, 1)
		go func() {
			_, err := p.Run()
			run2Done <- err
		}()
		<-secondStarted
		synctest.Wait()

		// Release Run 1's stale probe (allowed=false) while Run 2 is probing.
		close(releaseFirst)
		synctest.Wait()

		// Now release Run 2's probe (allowed=true); Run 2 must use passthrough.
		close(releaseSecond)
		synctest.Wait()
		p.Quit()
		if err := <-run2Done; err != nil {
			t.Fatalf("second Run failed: %v", err)
		}

		if got := out.since(mark); !strings.Contains(got, "\x1bPtmux;") {
			t.Fatalf("second Run did not use tmux passthrough (stale probe from first Run won): %q", got)
		}
	})
}
