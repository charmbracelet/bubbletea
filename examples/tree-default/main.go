package main

import (
	"fmt"
	"os"

	"charm.land/bubbles/v2/tree"
	tea "charm.land/bubbletea/v2"
)

const (
	width  = 70
	height = 14
)

type model struct {
	tree tree.Model
}

func (m model) Init() tea.Cmd {
	return nil
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.tree.SetSize(min(width, msg.Width), min(height, msg.Height))
		m.tree.SetYOffset(m.tree.YOffset()) // keep the selected node in view
	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		}
	}
	m.tree, cmd = m.tree.Update(msg)
	return m, cmd
}

func (m model) View() tea.View {
	return tea.NewView(m.tree.View())
}

func main() {
	t := tree.New(tree.Root("~/charm").
		Child(
			tree.Root("amolith").Close(),
			tree.Root("andrey").
				Child(
					tree.Root("snacks").Close(),
					tree.Root("tools").
						Child("helix",
							"task",
						),
				),
			tree.Root("drew").Close(),
			tree.Root("kieran").
				Child(
					tree.Root("tools").
						Child(
							"nixos",
							"jj",
						),
				),
		), width, height)
	t.SetCursorCharacter("•")

	if _, err := tea.NewProgram(model{tree: t}).Run(); err != nil {
		fmt.Println("Oh no:", err)
		os.Exit(1)
	}
}
