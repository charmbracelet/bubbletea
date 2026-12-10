// This example shows a picture next to some text. Move it with the arrow
// keys, hide it with space, and switch between inline and full-window modes
// with "a".
//
// It draws a made-up picture, or the one given as an argument:
//
//	go run ./image photo.png
package main

import (
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// The size of the image, in cells.
const width, height = 24, 12

type model struct {
	picture  image.Image
	x, y     int
	hidden   bool
	alt      bool
	protocol string
}

func (m model) Init() tea.Cmd {
	return nil
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.ImageSupportMsg:
		m.protocol = msg.Protocol.String()
	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "esc", "ctrl+c":
			return m, tea.Quit
		case "left":
			m.x--
		case "right":
			m.x++
		case "up":
			m.y--
		case "down":
			m.y++
		case "space":
			m.hidden = !m.hidden
		case "a":
			m.alt = !m.alt
		case "e":
			editor := os.Getenv("EDITOR")
			if editor == "" {
				editor = "vi"
			}
			return m, tea.ExecProcess(exec.Command(editor), nil) //nolint:gosec
		case "ctrl+z":
			return m, tea.Suspend
		}
	}
	return m, nil
}

func (m model) View() tea.View {
	lines := []string{
		"Bubble Tea images",
		"",
		"arrows  move",
		"space   hide",
		"a       alt screen",
		"e       editor",
		"ctrl+z  suspend",
		"q       quit",
		"",
		"drawn with " + m.protocol,
	}
	// In inline mode, the view is as tall as its content, so leave lines for
	// the image.
	for len(lines) < m.y+height {
		lines = append(lines, "")
	}

	v := tea.NewView(strings.Join(lines, "\n"))
	v.AltScreen = m.alt
	if !m.hidden {
		v.Images = []tea.Image{{
			Image:  m.picture,
			X:      22 + m.x,
			Y:      m.y,
			Width:  width,
			Height: height,
		}}
	}
	return v
}

func main() {
	picture := planet(240)
	if len(os.Args) > 1 {
		f, err := os.Open(os.Args[1])
		if err != nil {
			fmt.Println("Error opening picture:", err)
			os.Exit(1)
		}
		picture, _, err = image.Decode(f)
		_ = f.Close()
		if err != nil {
			fmt.Println("Error decoding picture:", err)
			os.Exit(1)
		}
	}

	if _, err := tea.NewProgram(model{picture: picture}).Run(); err != nil {
		fmt.Println("Error running program:", err)
		os.Exit(1)
	}
}

// planet draws a colorful ball on a transparent background.
func planet(size int) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	r := float64(size) / 2
	for y := range size {
		for x := range size {
			dx, dy := float64(x)+0.5-r, float64(y)+0.5-r
			d := math.Hypot(dx, dy) / r
			if d > 1 {
				continue
			}
			hue := math.Atan2(dy, dx)/(2*math.Pi) + 0.5
			light := 1 - 0.6*math.Hypot(dx/r+0.4, dy/r+0.4)
			img.SetNRGBA(x, y, hsl(hue, 0.8, max(light, 0.1)))
		}
	}
	return img
}

// hsl returns a color from its hue, saturation, and lightness, all from 0
// to 1.
func hsl(h, s, l float64) color.NRGBA {
	f := func(n float64) uint8 {
		k := math.Mod(n+h*12, 12)
		a := s * min(l, 1-l)
		return uint8(255 * (l - a*max(-1, min(k-3, 9-k, 1))))
	}
	return color.NRGBA{R: f(0), G: f(8), B: f(4), A: 255}
}
