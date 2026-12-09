package main

import (
	"fmt"
	"os"
	"slices"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

const maxDialogs = 999

// Styles
var (
	bgTextStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("239")).
			Padding(1, 2)

	bgWhitespace = []lipgloss.WhitespaceOption{
		lipgloss.WithWhitespaceChars("/"),
		lipgloss.WithWhitespaceStyle(lipgloss.NewStyle().Foreground(lipgloss.Color("238"))),
	}

	dialogWordStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#E7E1CC"))

	dialogStyle = dialogWordStyle.
			Width(36).
			Height(8).
			Padding(1, 3).
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#874BFD"))

	hoveredDialogStyle = dialogStyle.
				BorderForeground(lipgloss.Color("#F25D94"))

	specialWordLightColor = lipgloss.Color("#43BF6D")
	specialWordDarkColor  = lipgloss.Color("#73F59F")

	buttonStyle = lipgloss.NewStyle().
			Padding(0, 3).
			Foreground(lipgloss.Color("#FFF7DB")).
			Background(lipgloss.Color("#6124DF"))

	hoveredButtonStyle = buttonStyle.
				Background(lipgloss.Color("#FF5F87"))
)

// Model

type model struct {
	specialWordStyle lipgloss.Style
	width, height    int
	dialogs          []dialog
	spawned          int    // the number of dialogs spawned so far
	hovered          string // the ID of the layer under the mouse
	dragID           string // the ID of the dialog being dragged
	grabX, grabY     int    // where the dragged dialog was grabbed
}

func (m model) Init() tea.Cmd {
	return tea.RequestBackgroundColor
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height

	case tea.BackgroundColorMsg:
		if msg.IsDark() {
			m.specialWordStyle = m.specialWordStyle.Foreground(specialWordDarkColor)
		} else {
			m.specialWordStyle = m.specialWordStyle.Foreground(specialWordLightColor)
		}

	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "ctrl+c", "esc":
			return m, tea.Quit
		}

	// The mouse moved onto another layer, or off them all.
	case tea.LayerHoverMsg:
		m.hovered = msg.ID

	// Pressing on a dialog grabs it, and brings it to the top.
	case tea.LayerPressMsg:
		if i := m.dialogIndex(msg.ID); i >= 0 && msg.Mouse.Button == tea.MouseLeft {
			m.dragID = msg.ID
			m.grabX, m.grabY = msg.X, msg.Y
			d := m.dialogs[i]
			m.dialogs = append(slices.Delete(m.dialogs, i, i+1), d)
		}

	// The grabbed dialog follows the mouse until the button comes up.
	case tea.MouseMotionMsg:
		if i := m.dialogIndex(m.dragID); i >= 0 {
			d := &m.dialogs[i]
			w, h := lipgloss.Size(d.windowView(m.specialWordStyle, false))
			mouse := msg.Mouse()
			d.x = clamp(mouse.X-m.grabX, 0, m.width-w)
			d.y = clamp(mouse.Y-m.grabY, 0, m.height-h)
		}

	case tea.MouseReleaseMsg:
		m.dragID = ""

	// Clicking the background spawns a dialog, and clicking the button of a
	// dialog closes it.
	case tea.LayerClickMsg:
		if msg.Mouse.Button != tea.MouseLeft {
			break
		}
		if msg.ID == "bg" && len(m.dialogs) < maxDialogs {
			m.dialogs = append(m.dialogs, m.newDialog(msg.Mouse.X, msg.Mouse.Y))
		}
		m.dialogs = slices.DeleteFunc(m.dialogs, func(d dialog) bool {
			return d.buttonID == msg.ID
		})
	}

	return m, nil
}

func (m model) View() tea.View {
	var body string

	n := len(m.dialogs)
	if n > 0 {
		body += "Drag to move. "
	}
	if n == 0 {
		body += "Click to spawn."
	} else if n < maxDialogs {
		body += fmt.Sprintf("Click to spawn up to %d more.", maxDialogs-n)
	}
	body += "\n\nPress q to quit."

	bg := lipgloss.Place(
		m.width,
		m.height,
		lipgloss.Top,
		lipgloss.Left,
		bgTextStyle.Render(body),
		bgWhitespace...,
	)

	// The background is a layer with an ID too, so that clicks on it can be
	// told from clicks on the dialogs. Each dialog is above the ones before
	// it, and its button above it.
	var v tea.View
	v.Layers = []*lipgloss.Layer{lipgloss.NewLayer(bg).ID("bg")}
	for i, d := range m.dialogs {
		v.Layers = append(v.Layers, d.view(m.specialWordStyle, m.hovered, 2*i+1))
	}
	v.MouseMode = tea.MouseModeAllMotion
	v.AltScreen = true

	return v
}

func (m *model) newDialog(x, y int) dialog {
	m.spawned++
	d := dialog{
		id:       fmt.Sprintf("dialog-%d", m.spawned),
		buttonID: fmt.Sprintf("button-%d", m.spawned),
		text:     nextRandomWord(),
	}
	w, h := lipgloss.Size(d.windowView(m.specialWordStyle, false))
	d.x = clamp(x-w/2, 0, m.width-w)
	d.y = clamp(y-h/2, 0, m.height-h)
	return d
}

// dialogIndex returns the index of the dialog with the given ID, or -1 if
// there's none.
func (m model) dialogIndex(id string) int {
	return slices.IndexFunc(m.dialogs, func(d dialog) bool {
		return d.id == id
	})
}

// Dialog Windows

type dialog struct {
	id       string
	buttonID string
	x, y     int
	text     string
}

func (d dialog) buttonView(hovered bool) string {
	const label = "Run Away"

	if hovered {
		return hoveredButtonStyle.Render(label)
	}
	return buttonStyle.Render(label)
}

func (d dialog) windowView(specialWordStyle lipgloss.Style, hovered bool) string {
	style := dialogStyle
	if hovered {
		style = hoveredDialogStyle
	}

	s := specialWordStyle.Render(d.text) + dialogWordStyle.Render(" draws near. Command?")
	return style.Render(s)
}

// view returns the dialog as a layer at the given Z, with its button above
// it. hovered is the ID of the layer under the mouse.
func (d dialog) view(specialWordStyle lipgloss.Style, hovered string, z int) *lipgloss.Layer {
	const hGap, vGap = 3, 1

	window := d.windowView(specialWordStyle, hovered == d.id || hovered == d.buttonID)
	button := d.buttonView(hovered == d.buttonID)

	buttonX := lipgloss.Width(window) - lipgloss.Width(button) - 1 - hGap
	buttonY := lipgloss.Height(window) - lipgloss.Height(button) - 1 - vGap

	buttonLayer := lipgloss.NewLayer(button).
		ID(d.buttonID).
		X(buttonX).
		Y(buttonY).
		Z(z + 1)

	return lipgloss.NewLayer(window).
		ID(d.id).
		X(d.x).
		Y(d.y).
		Z(z).
		AddLayers(buttonLayer)
}

// Main

func main() {
	path := os.Getenv("TEA_LOGFILE")
	if path != "" {
		f, err := tea.LogToFile(path, "layers")
		if err != nil {
			fmt.Println("could not open logfile:", err)
			os.Exit(1)
		}
		defer f.Close()
	}

	if _, err := tea.NewProgram(model{}).Run(); err != nil {
		fmt.Println("Error while running program:", err)
		os.Exit(1)
	}
}

func clamp(n, min, max int) int {
	if n < min {
		return min
	}
	if n > max {
		return max
	}
	return n
}
