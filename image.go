package tea

import "image"

// Image is a picture shown in a [View], such as a logo, a photo, or a chart.
// Put it in [View.Images] and Bubble Tea draws it with the best method the
// terminal supports. Terminals that can't draw pictures get colored
// half-block characters instead, so an image shows up everywhere.
//
// An image covers its box: the Width×Height cells starting at column X and row
// Y of the view. Text of the view's Content under the box isn't shown, but its
// background color is: it fills the transparent parts of the picture and the
// parts of the box the picture doesn't cover. When images overlap, later ones
// in [View.Images] are drawn over earlier ones.
//
// Images are drawn over the text. To show something over part of an image,
// such as a dialog, show the image several times with the same picture and
// box, each with a Clip around the part that stays visible. The picture is
// sent to the terminal once for all of them.
//
// Parts of an image outside the view are cut off. In inline mode the view is
// as tall as its Content, so give the Content enough lines for the image.
//
// To move an image, change X and Y. To hide it, leave it out of the view.
// Bubble Tea sends the picture to the terminal once and only moves or removes
// it after that, for as long as the same picture stays in the view.
//
// Example:
//
//	```go
//	func (m model) View() tea.View {
//	  // Leave room for the image: ten lines next to the text.
//	  v := tea.NewView("Hello!" + strings.Repeat("\n", 9))
//	  v.Images = []tea.Image{{
//	    Image:  m.photo, // an image.Image, e.g. from png.Decode
//	    X:      10,
//	    Width:  20,
//	    Height: 10,
//	  }}
//	  return v
//	}
//	```
type Image struct {
	// Image is the picture to show.
	//
	// Bubble Tea recognizes a picture by its value, so for an image like
	// *image.RGBA, drawing into it doesn't change what's on screen. To show
	// different pixels, use a new image, or set Key.
	Image image.Image

	// Key, when set, recognizes the picture instead of its value: images
	// with the same Key show the same pixels, and the picture is sent to the
	// terminal again only when the Key changes. Use it when the view makes a
	// new image value for the same picture every time, such as with
	// SubImage, or when the picture changes in place.
	//
	// Example:
	//
	//	```go
	//	// A frame of an animation, cut from a sprite sheet.
	//	img := tea.Image{
	//	  Image: m.sheet.SubImage(m.frameRect()),
	//	  Key:   fmt.Sprintf("walk-%d", m.frame),
	//	}
	//	```
	Key string

	// X and Y are the column and row of the image's top-left cell, counted
	// from the view's top-left cell.
	X, Y int

	// Width and Height are the size of the image's box, in cells.
	//
	// When only one of them is set, the other one follows the picture's
	// aspect ratio. When both are zero, the image is shown at its natural
	// size, one picture pixel per screen pixel, and made smaller if it's
	// bigger than the screen. Its size doesn't depend on X and Y, so it
	// stays the same as it scrolls.
	Width, Height int

	// Fit is how the picture fills its box. The zero value, [FitContain],
	// shows the whole picture.
	Fit Fit

	// Clip, when set, limits the image to these cells, counted from the
	// view's top-left cell like X and Y. Use it to keep an image inside a
	// scrolled viewport or a panel smaller than the image. An empty clip
	// hides the image, so a clip worked out by intersecting the containers
	// around an image hides it once it's scrolled out of them.
	//
	// Example:
	//
	//	```go
	//	// A viewport at rows 2 to 12, scrolled down by m.offset rows.
	//	viewport := image.Rect(0, 2, 40, 12)
	//	img := tea.Image{Image: m.chart, Y: 2 - m.offset, Width: 40, Height: 20, Clip: &viewport}
	//	```
	Clip *image.Rectangle
}

// Fit is how an [Image] fills its box.
type Fit int

const (
	// FitContain scales the picture so all of it fits in the box, keeping its
	// aspect ratio, and centers it. The rest of the box stays empty. This is
	// the default.
	FitContain Fit = iota

	// FitCover scales the picture so it covers the whole box, keeping its
	// aspect ratio, and centers it. The parts that stick out are cut off.
	FitCover

	// FitStretch stretches the picture to fill the box, ignoring its aspect
	// ratio.
	FitStretch
)

// ImageProtocol is a way of drawing images in a terminal. Bubble Tea detects
// the best one the terminal supports, so most programs never need it. See
// [WithImageProtocol] and [ImageSupportMsg].
type ImageProtocol int

const (
	// ImageProtocolAuto lets Bubble Tea detect what the terminal supports.
	// This is the default.
	ImageProtocolAuto ImageProtocol = iota

	// ImageProtocolHalfBlocks draws images with half-block characters (▀) in
	// two colors per cell. It works in any terminal with colors, at a low
	// resolution.
	ImageProtocolHalfBlocks

	// ImageProtocolKitty draws images with the Kitty graphics protocol,
	// supported by kitty, Ghostty, Rex and yeoul.
	ImageProtocolKitty

	// ImageProtocolSixel draws images with Sixel graphics, supported by foot,
	// xterm, WezTerm, Windows Terminal, and tmux, among others.
	//
	// Drawing a Sixel image on the last row of the screen scrolls the screen
	// in most terminals, so that row is left empty. An inline view gets a
	// blank row below it when an image reaches its last row, if there's
	// room on the screen.
	ImageProtocolSixel

	// ImageProtocolITerm2 draws images with the iTerm2 inline images
	// protocol, supported by iTerm2 and WezTerm.
	ImageProtocolITerm2
)

// String returns the name of the protocol.
func (p ImageProtocol) String() string {
	switch p {
	case ImageProtocolAuto:
		return "Auto"
	case ImageProtocolHalfBlocks:
		return "HalfBlocks"
	case ImageProtocolKitty:
		return "Kitty"
	case ImageProtocolSixel:
		return "Sixel"
	case ImageProtocolITerm2:
		return "ITerm2"
	default:
		return "Unknown"
	}
}

// ImageSupportMsg reports how the terminal draws images. Bubble Tea checks
// the terminal once, the first time a view has an image or when you ask with
// [RequestImageSupport], and then sends this message. It's sent again when
// the size of a cell changes, for example with the font size, and when the
// terminal's answers come too late for the check, over a slow connection.
// Inside tmux with extended-keys, such late answers come as key presses
// instead.
//
// Images work without it: use it to adapt your program, for example to show
// a smaller image when it would be drawn with half-blocks, or to size an
// image's box to its picture.
//
// Example:
//
//	```go
//	func (m model) Init() tea.Cmd {
//	  return tea.RequestImageSupport
//	}
//
//	func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
//	  switch msg := msg.(type) {
//	  case tea.ImageSupportMsg:
//	    m.sharp = msg.Protocol != tea.ImageProtocolHalfBlocks
//	    // The rows to leave for a picture 30 cells wide.
//	    _, m.rows = msg.ImageSize(m.photo, 30, 0)
//	  }
//	  return m, nil
//	}
//	```
type ImageSupportMsg struct {
	// Protocol is how images are drawn. It's never [ImageProtocolAuto].
	Protocol ImageProtocol

	// CellWidth and CellHeight are the size of a cell in pixels, which gives
	// the shape of an image's box in cells. When the terminal doesn't tell,
	// they're 10 and 20, which Bubble Tea also uses before this message.
	CellWidth, CellHeight int
}

// ImageSize returns the size in cells of the box of an [Image] showing img
// with the given Width and Height, the same way Bubble Tea works it out. Use
// it to leave room for an image when only one of Width and Height is set.
//
// When both are zero, it returns the picture's natural size. Bubble Tea also
// makes a natural-size image smaller when it's bigger than the screen.
//
// Example:
//
//	```go
//	cols, rows := msg.ImageSize(m.photo, 30, 0) // cols is 30
//	```
func (m ImageSupportMsg) ImageSize(img image.Image, width, height int) (cols, rows int) {
	cw, ch := m.CellWidth, m.CellHeight
	if cw <= 0 || ch <= 0 {
		cw, ch = defaultCellWidth, defaultCellHeight
	}
	if img == nil {
		return 0, 0
	}
	return imageBox(Image{Image: img, Width: width, Height: height}, cw, ch, 0, 0)
}

// requestImageSupportMsg is an internal message that starts the image support
// check.
type requestImageSupportMsg struct{}

// RequestImageSupport is a command that checks how the terminal draws images.
// The answer arrives as an [ImageSupportMsg]. You only need it to know before
// you show an image: the first view with an image starts the same check.
func RequestImageSupport() Msg {
	return requestImageSupportMsg{}
}
