package tea

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"

	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/iterm2"
	"github.com/charmbracelet/x/ansi/kitty"
	"github.com/charmbracelet/x/ansi/sixel"
)

// The cell size in pixels assumed until the terminal reports it.
const (
	defaultCellWidth  = 10
	defaultCellHeight = 20
)

// imageCaps is what the renderer needs to know to draw images.
type imageCaps struct {
	// protocol is [ImageProtocolAuto] until the terminal has been checked.
	// Until then, images are left blank.
	protocol ImageProtocol

	// cellW and cellH are the size of a cell in pixels.
	cellW, cellH int

	// tmux reports whether Kitty graphics must go through tmux passthrough.
	tmux bool
}

// picture is a picture fitted into a box, with what the terminal has of it.
// The images of a frame with the same picture, box size, fit, and cell size
// share one, so the picture is fitted and sent once however many times it's
// shown.
type picture struct {
	img          image.Image
	key          string
	fit          Fit
	cols, rows   int // the box size, in cells
	cellW, cellH int // the cell size the canvas was made for

	// canvas is the picture fitted into the box, and pic the part of the
	// canvas the picture covers. Both are made when first needed.
	canvas *image.NRGBA
	pic    image.Rectangle

	// parts are the Kitty images the canvas is uploaded as, row by row, see
	// [kittyMaxCells]. Most pictures have one.
	parts []kittyPart

	// seqs are the Sixel and iTerm2 sequences of the images showing the
	// picture, so images showing the same part over the same backgrounds
	// share one.
	seqs map[seqKey]string
}

// kittyMaxCells is the most columns and rows a Kitty image can have. There are
// only this many diacritics to number them in its Unicode placeholders, so
// bigger pictures are uploaded in parts.
const kittyMaxCells = 297

// kittyPart is a part of a picture uploaded as a Kitty image.
type kittyPart struct {
	// id is the Kitty image ID, or zero when the part isn't uploaded, and fg
	// the foreground of its placeholders.
	id int
	fg ansi.IndexedColor
}

// seqKey tells apart the Sixel and iTerm2 sequences of a picture: the pixels
// they draw, box-relative, and the backgrounds they're blended into.
type seqKey struct {
	px image.Rectangle
	bg string
}

// matches reports whether the picture can show im in a cols×rows box of
// cw×ch-pixel cells.
func (p *picture) matches(im Image, cols, rows, cw, ch int) bool {
	return p.fit == im.Fit && p.cols == cols && p.rows == rows &&
		p.cellW == cw && p.cellH == ch && samePicture(p.img, p.key, im)
}

// samePicture reports whether im shows the picture img, recognized by key
// when either is set.
func samePicture(img image.Image, key string, im Image) bool {
	if key != "" || im.Key != "" {
		return key == im.Key
	}
	return sameImage(img, im.Image)
}

// screenImage is an image of a frame, with what the renderer has sent to the
// terminal for it.
type screenImage struct {
	*picture

	// vis are the visible cells of the box in screen coordinates, and off is
	// the box-relative position of the first one.
	vis uv.Rectangle
	off image.Point

	// under are the backgrounds of the text under the visible cells, row by
	// row, for half blocks, whose cells have the picture's colors.
	under []color.Color

	// For Sixel and iTerm2: seq is the key of the sequence the image was last
	// drawn with. The screen cells can stay the same as a picture scrolls
	// behind a clip, so remember both the cells and the offset into the box.
	seq      seqKey
	drawn    bool
	drawnAt  uv.Rectangle
	drawnOff image.Point
	layer    int // position in the last frame, back to front
}

// imageCell marks a cell covered by an image that's drawn over the text,
// with Sixel or iTerm2, or not drawn yet. It's a blank that differs from any
// other blank, so the text renderer leaves it alone while the image is there
// and writes over it once the image is gone.
var imageCell = uv.Cell{Content: " ", Width: 1, Style: uv.Style{Attrs: uv.AttrConceal}}

// overlay reports whether images are drawn over the text, rather than as
// text, so they must be drawn again whenever the text under them is.
func (c imageCaps) overlay() bool {
	return c.protocol == ImageProtocolSixel || c.protocol == ImageProtocolITerm2
}

// setImageCaps implements renderer.
func (s *cursedRenderer) setImageCaps(c imageCaps) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.cellW <= 0 || c.cellH <= 0 {
		c.cellW, c.cellH = defaultCellWidth, defaultCellHeight
	}
	if c != s.imgCaps {
		s.imgCaps = c
		s.imgDirty = true
	}
}

// layoutImages matches the images of a view to the ones of the last frame,
// so pictures the terminal already has are reused, and works out which cells
// each one covers. top is the number of view rows above the screen. It
// returns the images of the last frame that are gone.
func (s *cursedRenderer) layoutImages(imgs []Image, top int) (gone []*screenImage) {
	cw, ch := s.imgCaps.cellW, s.imgCaps.cellH
	bounds := s.cellbuf.Bounds()
	if s.spareRow {
		bounds.Max.Y--
	}
	type placed struct {
		p        *picture
		box, vis uv.Rectangle
	}
	var next []placed
	for _, im := range imgs {
		if im.Image == nil {
			continue
		}
		cols, rows := imageBox(im, cw, ch, s.width, s.height)
		if cols <= 0 || rows <= 0 {
			continue
		}
		box := uv.Rect(im.X, im.Y-top, cols, rows)
		vis := box.Intersect(imageBounds(im, bounds, top))

		var p *picture
		for _, e := range s.images {
			if e.matches(im, cols, rows, cw, ch) {
				p = e.picture
				break
			}
		}
		for _, n := range next {
			if p == nil && n.p.matches(im, cols, rows, cw, ch) {
				p = n.p
			}
		}
		if p == nil {
			p = &picture{img: im.Image, key: im.Key, fit: im.Fit, cols: cols, rows: rows, cellW: cw, cellH: ch}
		}
		next = append(next, placed{p, box, vis})
	}

	// Images keep the image of the last frame at the same cells, which is
	// already drawn, and only then take one that moved, whose drawing may
	// be reused. Doing all exact matches first keeps an added image from
	// taking the one an unchanged image would have kept.
	old := s.images
	used := make([]bool, len(old))
	s.images = make([]*screenImage, len(next))
	for _, same := range []bool{true, false} {
		for i, n := range next {
			if s.images[i] != nil {
				continue
			}
			for j, o := range old {
				if !used[j] && o.picture == n.p && (!same || o.vis == n.vis) {
					used[j], s.images[i] = true, o
					break
				}
			}
		}
	}
	for i, n := range next {
		e := s.images[i]
		if e == nil {
			e = &screenImage{picture: n.p}
			s.images[i] = e
		}
		e.vis, e.off = n.vis, n.vis.Min.Sub(n.box.Min)
	}
	for i, o := range old {
		if !used[i] {
			gone = append(gone, o)
		}
	}
	return gone
}

// imageBounds returns the cells of the screen an image may cover: bounds,
// limited to the image's clip. top is the number of view rows above the
// screen.
func imageBounds(im Image, bounds uv.Rectangle, top int) uv.Rectangle {
	if im.Clip == nil {
		return bounds
	}
	if im.Clip.Empty() {
		return image.Rectangle{}
	}
	return bounds.Intersect(im.Clip.Sub(image.Pt(0, top)))
}

// sixelSpareRow reports whether an inline view of the given height needs a
// blank row below it. A Sixel image on the last row of the screen scrolls
// it, and the last row of an inline view may be the last row of the screen.
// A view as tall as the screen has no room for it.
func (s *cursedRenderer) sixelSpareRow(imgs []Image, height int) bool {
	if s.imgCaps.protocol != ImageProtocolSixel || height >= s.height {
		return false
	}
	for _, im := range imgs {
		if im.Image == nil {
			continue
		}
		cols, rows := imageBox(im, s.imgCaps.cellW, s.imgCaps.cellH, s.width, s.height)
		vis := uv.Rect(im.X, im.Y, cols, rows).Intersect(imageBounds(im, uv.Rect(0, 0, s.width, height), 0))
		if !vis.Empty() && vis.Max.Y == height {
			return true
		}
	}
	return false
}

// drawImageCells writes the cells covered by images into the screen buffer,
// uploading Kitty images first. It returns the sequence deleting the Kitty
// images that are gone, to be written once the frame no longer shows them,
// or before a switch between the main and alt screens.
func (s *cursedRenderer) drawImageCells(gone []*screenImage, switchScreen bool) (deletes string) {
	if s.imgCaps.protocol == ImageProtocolKitty {
		deletes = s.kittyDeletes(gone, switchScreen)
	}

	for _, e := range s.images {
		e.under = nil
		if e.vis.Empty() {
			continue
		}
		switch s.imgCaps.protocol {
		case ImageProtocolHalfBlocks:
			s.drawHalfBlocks(e)
		case ImageProtocolKitty:
			s.drawKitty(e)
		default:
			for y := e.vis.Min.Y; y < e.vis.Max.Y; y++ {
				for x := e.vis.Min.X; x < e.vis.Max.X; x++ {
					c := imageCell
					c.Style.Bg = s.cellBg(x, y)
					c.Link = s.cellLink(x, y)
					s.cellbuf.SetCell(x, y, &c)
				}
			}
		}
	}
	return deletes
}

// drawKitty writes the Unicode placeholders of the visible cells of a Kitty
// image, uploading the parts of the picture they show first.
func (s *cursedRenderer) drawKitty(e *screenImage) {
	const size = kittyMaxCells
	partCols := ceilDiv(e.cols, size)
	if e.parts == nil {
		e.parts = make([]kittyPart, partCols*ceilDiv(e.rows, size))
	}
	origin := e.vis.Min.Sub(e.off) // the first cell of the box, on the screen
	rel := e.vis.Sub(origin)       // the visible cells, relative to the box
	for py := rel.Min.Y / size; py*size < rel.Max.Y; py++ {
		for px := rel.Min.X / size; px*size < rel.Max.X; px++ {
			cells := image.Rect(px*size, py*size, min((px+1)*size, e.cols), min((py+1)*size, e.rows))
			part := &e.parts[py*partCols+px]
			if part.id == 0 {
				part.id, part.fg = s.nextKittyID()
				canvas := e.canvasFor(e.cellW, e.cellH).SubImage(image.Rect(
					cells.Min.X*e.cellW, cells.Min.Y*e.cellH, cells.Max.X*e.cellW, cells.Max.Y*e.cellH))
				_, _ = s.scr.WriteString(kittyUpload(canvas, part.id, cells.Dx(), cells.Dy(), s.kittyWrap))
			}
			shown := cells.Intersect(rel)
			for row := shown.Min.Y; row < shown.Max.Y; row++ {
				for col := shown.Min.X; col < shown.Max.X; col++ {
					x, y := origin.X+col, origin.Y+row
					s.cellbuf.SetCell(x, y, &uv.Cell{
						Content: string([]rune{
							kitty.Placeholder,
							kitty.Diacritic(row - cells.Min.Y), kitty.Diacritic(col - cells.Min.X), kitty.Diacritic(part.id >> 24),
						}),
						Width: 1,
						Style: uv.Style{Fg: part.fg, Bg: s.cellBg(x, y)},
						Link:  s.cellLink(x, y),
					})
				}
			}
		}
	}
}

// deleteKitty returns the sequence deleting the Kitty images of a picture.
func (s *cursedRenderer) deleteKitty(p *picture) string {
	var dels strings.Builder
	for _, part := range p.parts {
		if part.id != 0 {
			dels.WriteString(s.kittyWrap(kittyDelete(part.id)))
		}
	}
	p.parts = nil
	return dels.String()
}

// bgAt returns the background of the text under the cell x, y of the image.
func (e *screenImage) bgAt(s *cursedRenderer, x, y int) color.Color {
	if e.under != nil {
		return e.under[(y-e.vis.Min.Y)*e.vis.Dx()+x-e.vis.Min.X]
	}
	return s.cellBg(x, y)
}

// cellBg returns the background of a cell of the screen buffer. Images keep
// it, so it shows through their transparent parts.
func (s *cursedRenderer) cellBg(x, y int) color.Color {
	if c := s.cellbuf.CellAt(x, y); c != nil {
		return c.Style.Bg
	}
	return nil
}

// cellLink returns the hyperlink of a cell of the screen buffer. Images keep
// it, so a link under an image still works where the terminal allows.
func (s *cursedRenderer) cellLink(x, y int) uv.Link {
	if c := s.cellbuf.CellAt(x, y); c != nil {
		return c.Link
	}
	return uv.Link{}
}

// eraseImage erases the cells of an image on screen to the background of the
// text under it. The text renderer leaves the pen reset, and so does this.
func (s *cursedRenderer) eraseImage(e *screenImage) {
	r := e.vis
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; {
			bg, link := e.bgAt(s, x, y), s.cellLink(x, y)
			n := 1
			for x+n < r.Max.X && colorEqual(e.bgAt(s, x+n, y), bg) && s.cellLink(x+n, y) == link {
				n++
			}
			s.scr.MoveTo(x, y)
			switch st := uv.ConvertStyle(uv.Style{Bg: bg}, s.profile); {
			case link.URL != "":
				// Erasing would drop the link, so write blanks. They move the
				// cursor, except past the right edge: go to a known column.
				_, _ = s.scr.WriteString(st.String() + ansi.SetHyperlink(link.URL, link.Params) +
					strings.Repeat(" ", n) + ansi.ResetHyperlink() + ansi.ResetStyle + "\r")
				s.scr.SetPosition(0, y)
			case bg != nil:
				_, _ = s.scr.WriteString(st.String() + ansi.EraseCharacter(n) + ansi.ResetStyle)
			default:
				_, _ = s.scr.WriteString(ansi.EraseCharacter(n))
			}
			x += n
		}
	}
}

// kittyDeletes returns the sequence deleting the Kitty images that are gone.
// Kitty keeps images for each screen, so before a switch between the main
// and alt screens, it deletes all images, to upload them again to the new
// screen. Inside tmux, the terminal stays on the screen tmux draws both of
// the program's screens on, so the images stay too. tmux would also drop an
// upload sent while it redraws the window after the switch.
func (s *cursedRenderer) kittyDeletes(gone []*screenImage, switchScreen bool) string {
	var dels strings.Builder
	for _, e := range gone {
		if !slices.ContainsFunc(s.images, func(o *screenImage) bool { return o.picture == e.picture }) {
			dels.WriteString(s.deleteKitty(e.picture))
		}
	}
	if switchScreen && !s.imgCaps.tmux {
		for _, e := range s.images {
			dels.WriteString(s.deleteKitty(e.picture))
		}
	}
	return dels.String()
}

// drawImagesOver draws the Sixel and iTerm2 images that aren't on screen yet,
// moved, or had text written over them. erased reports whether the screen was
// cleared.
func (s *cursedRenderer) drawImagesOver(gone []*screenImage, erased bool) {
	if !s.imgCaps.overlay() {
		return
	}

	// Cells a drawn image no longer covers get their text back, which may
	// wipe part of an image under or over it.
	var dirty []uv.Rectangle
	for _, e := range gone {
		if e.drawn {
			dirty = append(dirty, e.drawnAt)
		}
	}
	redraw := make([]bool, len(s.images))
	highest := -1
	for i, e := range s.images {
		if e.drawn && e.drawnAt != e.vis {
			dirty = append(dirty, e.drawnAt)
		}
		if e.vis.Empty() {
			e.drawn = false
			continue
		}
		// An image can come to the front without moving. Check for a
		// previously higher layer only if the order changed.
		raised := e.drawn && e.layer < highest && slices.ContainsFunc(s.images[:i], func(prev *screenImage) bool {
			return prev.drawn && prev.layer > e.layer && prev.vis.Overlaps(e.vis)
		})
		if e.drawn {
			highest = max(highest, e.layer)
		}
		if erased || !e.drawn || e.drawnAt != e.vis || e.drawnOff != e.off || raised || s.scr.Painted(e.vis) {
			redraw[i] = true
			dirty = append(dirty, e.vis)
		}
	}
	// Images overlapping one that's drawn again are drawn again too, so
	// they stay stacked in order.
	for more := true; more; {
		more = false
		for i, e := range s.images {
			if !redraw[i] && !e.vis.Empty() && slices.ContainsFunc(dirty, e.vis.Overlaps) {
				redraw[i], more = true, true
				dirty = append(dirty, e.vis)
			}
		}
	}

	// Cells that stay covered keep the old pixels, which would show through
	// the transparent parts of the new ones, so they're cleared first.
	for i, e := range s.images {
		if redraw[i] && !erased {
			s.eraseImage(e)
		}
	}

	// A Sixel image on the last row of the screen scrolls it, so it's cut
	// off there. Inline views shorter than the screen get a spare row below
	// them instead, see sixelSpareRow.
	bottom := min(s.cellbuf.Height(), s.height-1)
	for i, e := range s.images {
		e.layer = i
		if !redraw[i] {
			continue
		}
		e.drawn, e.drawnAt, e.drawnOff = true, e.vis, e.off
		draw := e.vis
		if s.imgCaps.protocol == ImageProtocolSixel {
			draw.Max.Y = min(draw.Max.Y, bottom)
		}
		if at, seq := e.overlaySeq(s.imgCaps.protocol, draw, s.cellBg); seq != "" {
			s.scr.MoveTo(at.X, at.Y)
			_, _ = s.scr.WriteString(ansi.SaveCursor + seq + ansi.RestoreCursor)
		}
	}

	// Keep only the sequences images may be drawn with again.
	keep := make(map[*picture]map[seqKey]bool)
	for _, e := range s.images {
		if keep[e.picture] == nil {
			keep[e.picture] = make(map[seqKey]bool)
		}
		keep[e.picture][e.seq] = true
	}
	for p, keys := range keep {
		maps.DeleteFunc(p.seqs, func(k seqKey, _ string) bool { return !keys[k] })
	}
}

// imageCellRows returns the rows the images of the last frame covered.
func (s *cursedRenderer) imageCellRows() map[int]bool {
	rows := make(map[int]bool)
	for _, e := range s.images {
		for y := e.vis.Min.Y; y < e.vis.Max.Y; y++ {
			rows[y] = true
		}
	}
	return rows
}

// clearImages removes all images from the screen and forgets them. It's used
// when the renderer closes, before another program gets the terminal.
func (s *cursedRenderer) clearImages() {
	for _, e := range s.images {
		_, _ = s.scr.WriteString(s.deleteKitty(e.picture))
		if s.lastView != nil && s.lastView.AltScreen {
			// Leaving the alt screen takes the images with it.
			continue
		}
		s.eraseImage(e)
	}
	s.images = nil
}

// hasImagesOver reports whether images are drawn over the text.
func (s *cursedRenderer) hasImagesOver() bool {
	if !s.imgCaps.overlay() {
		return false
	}
	for _, e := range s.images {
		if e.drawn {
			return true
		}
	}
	return false
}

// drawHalfBlocks writes the cells of an image drawn with half blocks.
func (s *cursedRenderer) drawHalfBlocks(e *screenImage) {
	under := make([]color.Color, 0, e.vis.Dx()*e.vis.Dy())
	for y := e.vis.Min.Y; y < e.vis.Max.Y; y++ {
		for x := e.vis.Min.X; x < e.vis.Max.X; x++ {
			under = append(under, s.cellBg(x, y))
		}
	}
	e.under = under
	if s.profile <= colorprofile.Ascii {
		// Without colors, half blocks would only show their shape.
		for y := e.vis.Min.Y; y < e.vis.Max.Y; y++ {
			for x := e.vis.Min.X; x < e.vis.Max.X; x++ {
				s.cellbuf.SetCell(x, y, &uv.Cell{Content: " ", Width: 1, Style: uv.Style{Bg: e.bgAt(s, x, y)}, Link: s.cellLink(x, y)})
			}
		}
		return
	}
	canvas := e.canvasFor(1, 2)
	for y := e.vis.Min.Y; y < e.vis.Max.Y; y++ {
		for x := e.vis.Min.X; x < e.vis.Max.X; x++ {
			cx, cy := x-e.vis.Min.X+e.off.X, 2*(y-e.vis.Min.Y+e.off.Y)
			c := halfBlockCell(canvas.NRGBAAt(cx, cy), canvas.NRGBAAt(cx, cy+1), e.bgAt(s, x, y))
			c.Link = s.cellLink(x, y)
			s.cellbuf.SetCell(x, y, &c)
		}
	}
}

// halfBlockCell returns a cell showing two pixels, one above the other, with
// bg showing through the transparent ones. Without a background, the
// terminal's own shows through the pixels that are mostly transparent.
func halfBlockCell(top, bottom color.NRGBA, bg color.Color) uv.Cell {
	if bg != nil {
		if top.A == 0 && bottom.A == 0 {
			return uv.Cell{Content: " ", Width: 1, Style: uv.Style{Bg: bg}}
		}
		return uv.Cell{Content: "▀", Width: 1, Style: uv.Style{Fg: blendOver(top, bg), Bg: blendOver(bottom, bg)}}
	}
	const opaque = 0x80
	t, b := top.A >= opaque, bottom.A >= opaque
	top.A, bottom.A = 0xff, 0xff
	switch {
	case t && b:
		return uv.Cell{Content: "▀", Width: 1, Style: uv.Style{Fg: top, Bg: bottom}}
	case t:
		return uv.Cell{Content: "▀", Width: 1, Style: uv.Style{Fg: top, Bg: bg}}
	case b:
		return uv.Cell{Content: "▄", Width: 1, Style: uv.Style{Fg: bottom, Bg: bg}}
	default:
		return uv.Cell{Content: " ", Width: 1, Style: uv.Style{Bg: bg}}
	}
}

// blendOver returns the opaque color of c drawn over bg.
func blendOver(c color.NRGBA, bg color.Color) color.NRGBA {
	r, g, b, _ := bg.RGBA()
	mix := func(fg uint8, bg uint32) uint8 {
		return uint8((uint32(fg)*uint32(c.A) + bg>>8*uint32(0xff-c.A) + 0x7f) / 0xff) //nolint:gosec // at most 0xff
	}
	return color.NRGBA{R: mix(c.R, r), G: mix(c.G, g), B: mix(c.B, b), A: 0xff}
}

// canvasFor returns the picture fitted into the box, with each cell px×py
// canvas pixels.
func (p *picture) canvasFor(px, py int) *image.NRGBA {
	if p.canvas == nil || p.canvas.Rect.Dx() != p.cols*px || p.canvas.Rect.Dy() != p.rows*py {
		p.canvas, p.pic = fitImage(p.img, p.fit, p.cols, p.rows, px, py, p.cellW, p.cellH)
	}
	return p.canvas
}

// overlaySeq returns the cell to draw the cells vis of a Sixel or iTerm2
// image at, and the sequence drawing them. bg returns the background of a
// cell of the screen.
func (e *screenImage) overlaySeq(protocol ImageProtocol, vis uv.Rectangle, bg func(x, y int) color.Color) (image.Point, string) {
	cw, ch := e.cellW, e.cellH
	canvas := e.canvasFor(cw, ch)
	rel := vis.Sub(e.vis.Min).Add(e.off) // the cells, relative to the box
	px := image.Rect(rel.Min.X*cw, rel.Min.Y*ch, rel.Max.X*cw, rel.Max.Y*ch).Intersect(e.pic)

	var cells image.Rectangle // box-relative cells the sequence covers
	if protocol == ImageProtocolSixel {
		// The picture keeps its last, partial band of six pixels: the
		// caller keeps Sixel off the screen's last row, so the room the
		// terminal makes for the whole band never scrolls the screen.
		// The picture starts on a cell boundary, see fitImage.
		cells.Min = image.Pt(px.Min.X/cw, px.Min.Y/ch)
	} else {
		// iTerm2 sizes images in cells, so the sequence covers whole cells.
		cells = image.Rect(px.Min.X/cw, px.Min.Y/ch, ceilDiv(px.Max.X, cw), ceilDiv(px.Max.Y, ch))
		px = image.Rect(cells.Min.X*cw, cells.Min.Y*ch, cells.Max.X*cw, cells.Max.Y*ch)
	}
	at := vis.Min.Add(cells.Min.Sub(rel.Min))
	if px.Empty() {
		return at, ""
	}

	// Sixel has no partial transparency, so the picture is blended into the
	// background of each cell. iTerm2 terminals blend it themselves.
	var bgs []color.Color
	var bgKey strings.Builder
	if protocol == ImageProtocolSixel {
		for y := px.Min.Y / ch; y < ceilDiv(px.Max.Y, ch); y++ {
			for x := px.Min.X / cw; x < ceilDiv(px.Max.X, cw); x++ {
				c := bg(vis.Min.X+x-rel.Min.X, vis.Min.Y+y-rel.Min.Y)
				bgs = append(bgs, c)
				fmt.Fprintf(&bgKey, "%v;", c)
			}
		}
	}
	key := seqKey{px: px, bg: bgKey.String()}
	e.seq = key
	if seq, ok := e.seqs[key]; ok {
		return at, seq
	}

	part := image.NewNRGBA(image.Rect(0, 0, px.Dx(), px.Dy()))
	draw.Draw(part, part.Rect, canvas, px.Min, draw.Src)
	if bgs != nil {
		cols := ceilDiv(px.Max.X, cw) - px.Min.X/cw
		for y := range part.Rect.Dy() {
			for x := range part.Rect.Dx() {
				c := part.NRGBAAt(x, y)
				cx, cy := (px.Min.X+x)/cw-px.Min.X/cw, (px.Min.Y+y)/ch-px.Min.Y/ch
				if c.A > 0 && c.A < 0xff && bgs[cy*cols+cx] != nil {
					part.SetNRGBA(x, y, blendOver(c, bgs[cy*cols+cx]))
				}
			}
		}
	}
	var buf bytes.Buffer
	var seq string
	if protocol == ImageProtocolSixel {
		_ = new(sixel.Encoder).Encode(&buf, part)
		seq = ansi.SixelGraphics(0, 1, 0, buf.Bytes())
	} else {
		_ = png.Encode(&buf, part)
		seq = ansi.ITerm2(iterm2.File{
			Inline:            true,
			Size:              int64(buf.Len()),
			Width:             iterm2.Cells(cells.Dx()),
			Height:            iterm2.Cells(cells.Dy()),
			IgnoreAspectRatio: true,
			DoNotMoveCursor:   true,
			Content:           []byte(base64.StdEncoding.EncodeToString(buf.Bytes())),
		})
	}
	if e.seqs == nil {
		e.seqs = make(map[seqKey]string)
	}
	e.seqs[key] = seq
	return at, seq
}

// kittyWrap wraps a Kitty graphics sequence for tmux, if needed.
func (s *cursedRenderer) kittyWrap(seq string) string {
	if s.imgCaps.tmux {
		return ansi.TmuxPassthrough(seq)
	}
	return seq
}

// kittyImageBase returns a random high byte for the Kitty image IDs of a
// renderer, so a program doesn't replace the images of another one still on
// screen.
func kittyImageBase() uint8 {
	var b [1]byte
	_, _ = rand.Read(b[:])
	return max(b[0], 1)
}

// nextKittyID returns a new Kitty image ID, and the 256-color foreground of
// its Unicode placeholders. The foreground gives the low byte of the ID and a
// diacritic its high byte, so the IDs use only those bytes, neither zero.
func (s *cursedRenderer) nextKittyID() (int, ansi.IndexedColor) {
	s.kittyLo++
	if s.kittyLo == 0 {
		s.kittyLo = 1
		s.kittyHi = max(s.kittyHi+1, 1)
	}
	return int(s.kittyHi)<<24 | int(s.kittyLo), ansi.IndexedColor(s.kittyLo)
}

// kittyUpload returns the sequence sending a canvas to the terminal and
// placing it on the Unicode placeholders of a cols×rows box.
func kittyUpload(canvas image.Image, id, cols, rows int, wrap func(string) string) string {
	var buf bytes.Buffer
	_ = kitty.EncodeGraphics(&buf, canvas, &kitty.Options{
		Action:           kitty.TransmitAndPut,
		ID:               id,
		Quiet:            2,
		Format:           kitty.PNG,
		Transmission:     kitty.Direct,
		VirtualPlacement: true,
		Columns:          cols,
		Rows:             rows,
		Chunk:            true,
		ChunkFormatter:   wrap,
	})
	return buf.String()
}

// kittyDelete returns the sequence deleting a Kitty image.
func kittyDelete(id int) string {
	o := kitty.Options{Action: kitty.Delete, Delete: kitty.DeleteID, DeleteResources: true, ID: id, Quiet: 2}
	return ansi.KittyGraphics(nil, o.Options()...)
}

// sameImage reports whether a and b are the same picture. Pictures that can't
// be compared are never the same, including those of a type that can be but
// holds a value that can't, such as a struct holding an [image.Image].
func sameImage(a, b image.Image) bool {
	if a == nil || b == nil {
		return a == b
	}
	return reflect.ValueOf(a).Comparable() && a == b
}

// imagesEqual reports whether two views have the same images.
func imagesEqual(a, b []Image) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].X != b[i].X || a[i].Y != b[i].Y || a[i].Width != b[i].Width ||
			a[i].Height != b[i].Height || a[i].Fit != b[i].Fit || !sameClip(a[i].Clip, b[i].Clip) ||
			!samePicture(a[i].Image, a[i].Key, b[i]) {
			return false
		}
	}
	return true
}

// sameClip reports whether two clips are the same.
func sameClip(a, b *image.Rectangle) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// imageBox returns the size of an image's box in cells, for cells of cw×ch
// pixels. maxW and maxH bound the natural size.
func imageBox(im Image, cw, ch, maxW, maxH int) (cols, rows int) {
	b := im.Image.Bounds()
	pw, ph := b.Dx(), b.Dy()
	if pw <= 0 || ph <= 0 {
		return 0, 0
	}
	cols, rows = max(im.Width, 0), max(im.Height, 0)
	switch {
	case cols > 0 && rows > 0:
	case cols > 0:
		rows = max(1, roundDiv(cols*cw*ph, pw*ch))
	case rows > 0:
		cols = max(1, roundDiv(rows*ch*pw, ph*cw))
	default:
		scale := 1.0
		if maxW > 0 {
			scale = min(scale, float64(maxW*cw)/float64(pw))
		}
		if maxH > 0 {
			scale = min(scale, float64(maxH*ch)/float64(ph))
		}
		cols = max(1, int(math.Round(float64(pw)*scale/float64(cw))))
		rows = max(1, int(math.Round(float64(ph)*scale/float64(ch))))
	}
	return cols, rows
}

// fitImage draws src into a canvas for a cols×rows box, with each cell px×py
// canvas pixels, as fit says. cw and ch are the size of a cell on screen,
// which gives the shape of a canvas pixel. It returns the canvas and the part
// of it the picture covers. A centered picture starts on a cell boundary, so
// the parts of the box around it can be left out.
func fitImage(src image.Image, fit Fit, cols, rows, px, py, cw, ch int) (*image.NRGBA, image.Rectangle) {
	w, h := cols*px, rows*py
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	sb := src.Bounds()
	sw, sh := float64(sb.Dx()), float64(sb.Dy())

	// The picture's position and size in canvas pixels.
	dx, dy, dw, dh := 0.0, 0.0, float64(w), float64(h)
	if fit != FitStretch {
		aspect := float64(cw*py) / float64(ch*px) // canvas pixel width / height
		sx, sy := dw*aspect/sw, dh/sh
		scale := min(sx, sy)
		if fit == FitCover {
			scale = max(sx, sy)
		}
		dw, dh = sw*scale/aspect, sh*scale
		dx, dy = (float64(w)-dw)/2, (float64(h)-dh)/2
		if dx > 0 {
			dx = math.Floor(dx/float64(px)) * float64(px)
		}
		if dy > 0 {
			dy = math.Floor(dy/float64(py)) * float64(py)
		}
	}
	pic := image.Rect(int(math.Floor(dx)), int(math.Floor(dy)), int(math.Ceil(dx+dw)), int(math.Ceil(dy+dh))).Intersect(dst.Rect)

	// Each canvas pixel is the average of up to 3×3 samples of the picture.
	at := pixelReader(src)
	fx, fy := sw/dw, sh/dh // picture pixels per canvas pixel
	nx, ny := min(max(int(math.Ceil(fx)), 1), 3), min(max(int(math.Ceil(fy)), 1), 3)
	for y := pic.Min.Y; y < pic.Max.Y; y++ {
		for x := pic.Min.X; x < pic.Max.X; x++ {
			var r, g, b, a, n uint64
			for j := range ny {
				sy := (float64(y) - dy + (float64(j)+0.5)/float64(ny)) * fy
				if sy < 0 || sy >= sh {
					continue
				}
				for i := range nx {
					sx := (float64(x) - dx + (float64(i)+0.5)/float64(nx)) * fx
					if sx < 0 || sx >= sw {
						continue
					}
					c := at(sb.Min.X+int(sx), sb.Min.Y+int(sy))
					r, g, b, a, n = r+uint64(c.R), g+uint64(c.G), b+uint64(c.B), a+uint64(c.A), n+1
				}
			}
			if n == 0 || a == 0 {
				continue
			}
			// Samples are premultiplied by alpha; canvas pixels aren't.
			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(r * 0xff / a), //nolint:gosec // at most 0xff
				G: uint8(g * 0xff / a), //nolint:gosec // at most 0xff
				B: uint8(b * 0xff / a), //nolint:gosec // at most 0xff
				A: uint8(a / n >> 8),   //nolint:gosec // at most 0xff
			})
		}
	}
	return dst, pic
}

// pixelReader returns a function reading the pixels of img.
func pixelReader(img image.Image) func(x, y int) color.RGBA64 {
	if img, ok := img.(image.RGBA64Image); ok {
		return img.RGBA64At
	}
	return func(x, y int) color.RGBA64 {
		return color.RGBA64Model.Convert(img.At(x, y)).(color.RGBA64) //nolint:forcetypeassert // the model returns RGBA64
	}
}

func roundDiv(a, b int) int {
	return (2*a + b) / (2 * b)
}

func ceilDiv(a, b int) int {
	return (a + b - 1) / b
}
