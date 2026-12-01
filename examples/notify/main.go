package main

// A program that sends desktop notifications. Press a key, switch to another
// window, and the notification shows up three seconds later.

import (
	"fmt"
	"log"
	"time"

	tea "charm.land/bubbletea/v2"
)

const delay = 3 * time.Second

type sendMsg tea.Notification

func main() {
	if _, err := tea.NewProgram(model{}).Run(); err != nil {
		log.Fatal(err)
	}
}

type model struct {
	support tea.NotificationSupportMsg
	focused bool
	sent    int
	status  string
}

func (m model) Init() tea.Cmd {
	return nil
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.NotificationSupportMsg:
		m.support = msg
	case tea.FocusMsg:
		m.focused = true
	case tea.BlurMsg:
		m.focused = false
	case tea.KeyPressMsg:
		switch msg.String() {
		case "n", "u":
			m.sent++
			n := sendMsg{
				Title:             "Bubble Tea",
				Body:              fmt.Sprintf("Notification #%d", m.sent),
				ID:                fmt.Sprintf("note-%d", m.sent),
				OnlyWhenUnfocused: msg.String() == "u",
			}
			m.status = fmt.Sprintf("Sending #%d in %s...", m.sent, delay)
			return m, tea.Tick(delay, func(time.Time) tea.Msg { return n })
		case "q", "ctrl+c":
			return m, tea.Quit
		}
	case sendMsg:
		m.status = "Sent " + msg.ID + "."
		return m, tea.SendNotification(tea.Notification(msg))
	case tea.NotificationClickedMsg:
		m.status = "You clicked " + msg.ID + "!"
	case tea.NotificationClosedMsg:
		m.status = "You closed " + msg.ID + "."
	}
	return m, nil
}

func (m model) View() tea.View {
	support := "not supported here, so nothing will show up"
	if m.support.Supported {
		support = "supported"
		if m.support.ReportsClicks {
			support += ", with click reports"
		}
	}
	focus := "focused"
	if !m.focused {
		focus = "not focused (or unknown)"
	}
	s := fmt.Sprintf("Notifications are %s. This window is %s.\n\n", support, focus)
	s += "n: notify in 3s\nu: notify in 3s, only if this window isn't focused\nq: quit\n\n"
	s += m.status + "\n"

	v := tea.NewView(s)
	v.ReportFocus = true
	return v
}
