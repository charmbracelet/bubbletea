package main

import (
	"fmt"
	"os"

	"charm.land/bubbles/v2/tree"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	ltree "charm.land/lipgloss/v2/tree"
)

var (
	selectedStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#EE6FF8")).Bold(true)
	pageStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	appStyle      = lipgloss.NewStyle().Padding(1)
)

type model struct {
	tree          tree.Model
	width, height int // of the terminal
}

func (m model) Init() tea.Cmd {
	return nil
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		}
	}
	m.tree, cmd = m.tree.Update(msg)

	// Leave room for the page numbers and the help, which grows when it's
	// opened.
	m.tree.Help.SetWidth(m.width - appStyle.GetHorizontalFrameSize())
	m.tree.SetSize(
		max(0, min(width, m.width-appStyle.GetHorizontalFrameSize()-pageWidth)),
		max(0, min(height, m.height-appStyle.GetVerticalFrameSize()-lipgloss.Height(m.helpView()))),
	)
	m.tree.SetYOffset(m.tree.YOffset()) // keep the selected node in view

	return m, cmd
}

func (m model) helpView() string {
	return "\n" + m.tree.Help.View(m.tree)
}

// pagesView shows the page numbers of the nodes in view.
func (m model) pagesView() string {
	nodes := m.tree.AllNodes()
	top := min(m.tree.ViewportYOffset(), len(nodes))
	bottom := min(top+m.tree.Height(), len(nodes))

	var numbers []string
	for i, node := range nodes[top:bottom] {
		style := pageStyle
		if top+i == m.tree.YOffset() {
			style = selectedStyle
		}
		if p, ok := node.GivenValue().(page); ok {
			numbers = append(numbers, style.Render(fmt.Sprintf("%*d", pageWidth, p.number)))
		}
	}
	return lipgloss.JoinVertical(lipgloss.Left, numbers...)
}

func (m model) View() tea.View {
	return tea.NewView(appStyle.Render(lipgloss.JoinVertical(
		lipgloss.Left,
		lipgloss.JoinHorizontal(lipgloss.Top, m.tree.View(), m.pagesView()),
		m.helpView(),
	)))
}

const (
	width     = 60
	height    = 10
	pageWidth = 3
)

func enumerator(_ ltree.Children, _ int) string {
	return "  "
}

func indenter(_ ltree.Children, _ int) string {
	return "    "
}

type page struct {
	title  string
	number int
}

func (p page) String() string {
	return p.title
}

func main() {
	t := tree.New(
		tree.Root(page{"Go Mistakes", 1}).
			Enumerator(enumerator).
			Indenter(indenter).
			Child(
				tree.Root(page{"Code and Project Organization", 2}).
					Child(page{"Unintended variable shadowing", 12}).
					Child(page{"Unnecessary nested code", 22}),
			).
			Child(
				tree.Root(page{"Data Types", 23}).
					Child(page{"Creating confusion with octal literals", 28}).
					Child(page{"Neglecting integer overflows", 52}),
			).
			Child(
				tree.Root(page{"Strings", 53}).
					Child(page{"Not understanding the concept of rune", 59}).
					Child(page{"Misusing trim functions", 61}),
			),
		width,
		height,
	)
	t.SetShowHelp(false) // shown below the page numbers instead
	t.SetStyles(tree.Styles{
		RootNodeStyle:     lipgloss.NewStyle().Foreground(lipgloss.Color("205")),
		SelectedNodeStyle: selectedStyle,
		CursorStyle:       selectedStyle,
	})
	t.SetClosedCharacter("📘")
	t.SetOpenCharacter("📖")

	if _, err := tea.NewProgram(model{tree: t}).Run(); err != nil {
		fmt.Println("Oh no:", err)
		os.Exit(1)
	}
}
