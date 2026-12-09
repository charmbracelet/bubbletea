// Package main is a counter with buttons. Each button is a layer with an ID,
// and Bubble Tea tells the program which one the mouse is on, in the alt
// screen or not.
package main

import (
	"fmt"
	"os"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

var (
	buttonStyle = lipgloss.NewStyle().
			Padding(0, 2).
			Foreground(lipgloss.Color("#FFF7DB")).
			Background(lipgloss.Color("#6124DF"))

	hoveredButtonStyle = buttonStyle.
				Background(lipgloss.Color("#F25D94"))

	helpStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))

	buttons = []struct{ id, label string }{
		{"add", "+1"},
		{"reset", "Reset"},
		{"quit", "Quit"},
	}
)

type model struct {
	count   int
	hovered string // the ID of the button under the mouse
	alt     bool
}

func (m model) Init() tea.Cmd {
	return nil
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.LayerHoverMsg:
		m.hovered = msg.ID

	case tea.LayerClickMsg:
		switch msg.ID {
		case "add":
			m.count++
		case "reset":
			m.count = 0
		case "quit":
			return m, tea.Quit
		}
		if !m.alt {
			// Print the click above the view, which moves down to make
			// room. The buttons go with it.
			return m, tea.Printf("Clicked %s at %d,%d in it.", msg.ID, msg.X, msg.Y)
		}

	case tea.KeyPressMsg:
		switch msg.String() {
		case "a":
			m.alt = !m.alt
		case "q", "ctrl+c":
			return m, tea.Quit
		}
	}
	return m, nil
}

func (m model) View() tea.View {
	v := tea.NewView(fmt.Sprintf("Clicked %d times.\n\n\n\n", m.count) +
		helpStyle.Render("a: toggle the alt screen • q: quit"))

	// The buttons go on the empty row in the middle.
	x := 0
	for _, b := range buttons {
		style := buttonStyle
		if b.id == m.hovered {
			style = hoveredButtonStyle
		}
		button := style.Render(b.label)
		v.Layers = append(v.Layers, lipgloss.NewLayer(button).ID(b.id).X(x).Y(2))
		x += lipgloss.Width(button) + 2
	}

	// Hover needs all the mouse's motion. Losing focus clears it, since the
	// mouse often left the window then.
	v.MouseMode = tea.MouseModeAllMotion
	v.ReportFocus = true
	v.AltScreen = m.alt
	return v
}

func main() {
	if _, err := tea.NewProgram(model{}).Run(); err != nil {
		fmt.Println("Error running program:", err)
		os.Exit(1)
	}
}
