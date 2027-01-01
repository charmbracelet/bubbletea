package tea

import (
	"encoding/base64"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// Notify returns a command that shows a desktop notification with a title and
// a body. It's the short form of [SendNotification].
//
// Bubble Tea picks the escape sequence the terminal understands. On terminals
// without notification support, Notify does nothing and prints nothing, so
// there is no need to check support first. See [RequestNotificationSupport]
// if you want to know anyway.
//
// The title may be empty, in which case the body is shown on its own. If both
// are empty, nothing is sent.
//
// Example:
//
//	```go
//	case buildDoneMsg:
//	    return m, tea.Notify("Build finished", "3 tests failed")
//	```
func Notify(title, body string) Cmd {
	return SendNotification(Notification{Title: title, Body: body})
}

// SendNotification returns a command that shows the given desktop
// notification. Use it instead of [Notify] when you need the extra options of
// [Notification], such as click reports or only notifying when the user is
// looking at another window.
//
// Example:
//
//	```go
//	return m, tea.SendNotification(tea.Notification{
//	    Title:             "Agent needs your input",
//	    Body:              "Approve the plan?",
//	    ID:                "approve-plan",
//	    OnlyWhenUnfocused: true,
//	})
//	```
func SendNotification(n Notification) Cmd {
	return func() Msg {
		return notificationMsg(n)
	}
}

// Notification is a desktop notification. Send it with [SendNotification].
// Every field is optional; the zero value of each one is a sensible default.
//
// Title and Body are plain text. Control characters (escape, newline, and so
// on) are removed or turned into spaces, and semicolons are turned into commas
// on terminals that use them as separators, so text from untrusted input is
// safe to show. Very long text is cut on Kitty-style terminals.
//
// Example:
//
//	```go
//	n := tea.Notification{
//	    Title:   "Deploy failed",
//	    Body:    "production: exit status 1",
//	    ID:      "deploy",
//	    Urgency: tea.UrgencyHigh,
//	}
//	return m, tea.SendNotification(n)
//	```
type Notification struct {
	// Title is the first line of the notification, usually shown in bold. If
	// it's empty, Body is shown on its own.
	//
	// Example:
	//
	//  ```go
	//  tea.Notification{Title: "Build finished"}
	//  ```
	Title string

	// Body is the text under the title. If it's empty, only Title is shown.
	//
	// Example:
	//
	//  ```go
	//  tea.Notification{Title: "Build finished", Body: "3 tests failed"}
	//  ```
	Body string

	// ID names the notification so you can tell which one was clicked. When
	// set, and the terminal supports it, Bubble Tea sends a
	// [NotificationClickedMsg] when the user clicks the notification. An empty
	// ID means you don't care about clicks.
	//
	// The ID may only contain letters, digits, and "_", "-", "+" and "."; other
	// characters are removed. Only Kitty-style terminals report clicks, and
	// only when the program reads input and doesn't run inside tmux or screen.
	// A click report can't be read once the program lets go of the terminal,
	// so notifications with an ID are closed when the program exits, suspends,
	// or runs [ExecProcess]. Leave ID empty for notifications that should stay.
	//
	// Example:
	//
	//  ```go
	//  tea.Notification{Title: "Tests done", ID: "tests"}
	//  // later, in Update:
	//  case tea.NotificationClickedMsg:
	//      if msg.ID == "tests" { m.showResults = true }
	//  ```
	ID string

	// OnlyWhenUnfocused shows the notification only if the user isn't looking
	// at the terminal window. Kitty-style terminals decide this themselves.
	// Elsewhere Bubble Tea uses the focus state reported by [FocusMsg] and
	// [BlurMsg], so set [View.ReportFocus]. While focus reporting is off or
	// the focus state is unknown, the notification is shown.
	//
	// Example:
	//
	//  ```go
	//  tea.Notification{Title: "Done", OnlyWhenUnfocused: true}
	//  ```
	OnlyWhenUnfocused bool

	// Urgency tells the desktop how important the notification is. The zero
	// value is [UrgencyNormal]. Only Kitty-style terminals pass it on;
	// elsewhere it's ignored.
	//
	// Example:
	//
	//  ```go
	//  tea.Notification{Title: "Disk full", Urgency: tea.UrgencyHigh}
	//  ```
	Urgency Urgency

	// Icon is a PNG, JPEG, or GIF image shown with the notification, ideally
	// 256x256. Only Kitty-style terminals show it; elsewhere it's ignored. It's
	// sent with every notification, so keep it small.
	//
	// Example:
	//
	//  ```go
	//  //go:embed icon.png
	//  var icon []byte
	//
	//  tea.Notification{Title: "Done", Icon: icon}
	//  ```
	Icon []byte
}

// Urgency is how important a [Notification] is. Desktops may use it to decide
// whether to play a sound or keep the notification on screen.
//
// Example:
//
//	```go
//	tea.Notification{Title: "Backup done", Urgency: tea.UrgencyLow}
//	```
type Urgency int

// Urgency levels for [Notification.Urgency].
//
// Example:
//
//	```go
//	tea.Notification{Title: "Server down", Urgency: tea.UrgencyHigh}
//	```
const (
	// UrgencyNormal is the default urgency.
	UrgencyNormal Urgency = iota
	// UrgencyLow is for notifications that can wait.
	UrgencyLow
	// UrgencyHigh is for notifications that need attention now.
	UrgencyHigh
)

// NotificationClickedMsg is sent when the user clicks a notification that was
// sent with an [Notification.ID]. Only Kitty-style terminals report clicks.
//
// Example:
//
//	```go
//	case tea.NotificationClickedMsg:
//	    m.status = "you clicked " + msg.ID
//	```
type NotificationClickedMsg struct {
	// ID is the [Notification.ID] of the clicked notification.
	ID string
}

// RequestNotificationSupport is a command that asks the terminal whether it
// can show desktop notifications. The answer arrives as a
// [NotificationSupportMsg]. You don't need it to send notifications: the first
// one starts the same check.
//
// Example:
//
//	```go
//	func (m model) Init() tea.Cmd {
//	    return tea.RequestNotificationSupport
//	}
//	```
func RequestNotificationSupport() Msg {
	return requestNotificationSupportMsg{}
}

// requestNotificationSupportMsg is the internal message behind
// [RequestNotificationSupport].
type requestNotificationSupportMsg struct{}

// NotificationSupportMsg tells the program whether the terminal can show
// desktop notifications. It's sent in answer to [RequestNotificationSupport],
// and again if a later reply from the terminal changes the answer. You don't
// need it: [Notify] is a no-op where notifications are not supported.
//
// Example:
//
//	```go
//	case tea.NotificationSupportMsg:
//	    m.canNotify = msg.Supported
//	```
type NotificationSupportMsg struct {
	// Supported reports whether notifications will be sent at all.
	Supported bool
	// ReportsClicks reports whether [NotificationClickedMsg] can be delivered.
	ReportsClicks bool
}

// notificationMsg is the internal message behind [SendNotification].
type notificationMsg Notification

// notificationQueryReplyMsg is the terminal's answer to the OSC 99 support
// query.
type notificationQueryReplyMsg struct {
	clicks bool
}

// notifyQueryTimeoutMsg ends the notification support check when the
// terminal doesn't answer.
type notifyQueryTimeoutMsg struct{}

// notifyQueryTimeout is how long to wait for the terminal to answer the
// notification support check.
const notifyQueryTimeout = time.Second

type notifyQueryState int

const (
	notifyQueryIdle notifyQueryState = iota
	notifyQueryRunning
	notifyQueryDone
)

// notifyProtocol is the escape sequence family used to send notifications.
type notifyProtocol int

const (
	notifyNone   notifyProtocol = iota
	notifyOSC9                  // iTerm2 style: body only.
	notifyOSC777                // urxvt style: title and body.
	notifyOSC99                 // Kitty style: title, body, IDs, clicks.
)

// notifyQueryID is the ID of the OSC 99 support query.
const notifyQueryID = "bubbletea"

// notifyMaxPayload is the largest OSC 99 title or body Kitty accepts in one
// chunk, before base64 encoding.
const notifyMaxPayload = 2048

// Notification protocol detection order:
//
//  1. A reply to the OSC 99 query (p=?). The terminal says it supports OSC 99,
//     which is the richest protocol, so it always wins.
//  2. Environment variables, checked by [notifyProtocolFromEnv]. These are
//     known before any reply arrives, and many survive inside tmux and over
//     SSH.
//  3. The XTVERSION reply, only queried when the environment gave no answer.
//  4. Otherwise notifications are not supported and nothing is sent.
//
// The terminal is only asked once the program sends its first notification
// with no protocol known yet, or calls [RequestNotificationSupport], so
// programs that never notify send no queries. Notifications sent while the
// check runs are held until it ends.
//
// Only one protocol is ever used for a notification, so it never shows twice.

// notifyProtocolFromEnv picks the notification protocol from environment
// variables set by known terminals. OSC 777 is preferred over OSC 9 where both
// work because it carries a title.
func notifyProtocolFromEnv(env uv.Environ) notifyProtocol {
	termName := strings.ToLower(env.Getenv("TERM"))
	termProg := strings.ToLower(env.Getenv("TERM_PROGRAM"))
	lcTerm := strings.ToLower(env.Getenv("LC_TERMINAL"))
	has := func(key string) bool { return env.Getenv(key) != "" }

	switch {
	case has("KITTY_WINDOW_ID") || strings.Contains(termName, "kitty"):
		return notifyOSC99
	case termProg == "ghostty" || strings.Contains(termName, "ghostty") || has("GHOSTTY_RESOURCES_DIR"),
		termProg == "wezterm" || has("WEZTERM_EXECUTABLE"),
		strings.HasPrefix(termName, "foot"),
		strings.HasPrefix(termName, "rxvt-unicode"),
		has("VTE_VERSION"),
		has("WT_SESSION"): // Windows Terminal 1.26+, with allowOSC777 on
		return notifyOSC777
	case termProg == "iterm.app" || lcTerm == "iterm2":
		return notifyOSC9
	}
	return notifyNone
}

// notifyProtocolFromVersion picks the notification protocol from an XTVERSION
// reply such as "WezTerm 20240203".
func notifyProtocolFromVersion(name string) notifyProtocol {
	name = strings.ToLower(name)
	switch {
	case strings.HasPrefix(name, "kitty"):
		return notifyOSC99
	case strings.HasPrefix(name, "wezterm"),
		strings.HasPrefix(name, "ghostty"),
		strings.HasPrefix(name, "foot"):
		return notifyOSC777
	case strings.HasPrefix(name, "iterm2"):
		return notifyOSC9
	}
	return notifyNone
}

// inMultiplexer reports whether the program runs inside tmux or GNU screen.
func inMultiplexer(env uv.Environ) bool {
	return env.Getenv("TMUX") != "" || env.Getenv("STY") != ""
}

// canQueryNotifications reports whether it's safe to send the OSC 99 query.
// The Linux console prints unknown OSC sequences, and multiplexers don't
// forward the reply.
func canQueryNotifications(env uv.Environ) bool {
	termName := env.Getenv("TERM")
	return !inMultiplexer(env) &&
		!strings.HasPrefix(termName, "linux") &&
		termName != "dumb"
}

// notificationSequence returns the escape sequence that shows n using proto,
// or "" if there is nothing to send. id is used for OSC 99 when n has no ID,
// and clicks enables click reports.
func notificationSequence(proto notifyProtocol, n Notification, id string, clicks bool, env uv.Environ) string {
	// Clean first: a title or body made only of control characters is
	// empty once cleaned, and must not produce an empty notification or
	// hide a real body behind an empty title.
	title := cleanNotificationText(n.Title, proto != notifyOSC99)
	body := cleanNotificationText(n.Body, proto != notifyOSC99)
	if title == "" {
		title, body = body, ""
	}
	if title == "" {
		return ""
	}

	var seq string
	switch proto {
	case notifyOSC9:
		text := title
		if body != "" {
			text += ": " + body
		}
		seq = ansi.Notify(text)
	case notifyOSC777:
		seq = ansi.URxvtExt("notify", title, body)
	case notifyOSC99:
		if userID := cleanNotificationID(n.ID); userID != "" {
			id = userID
		} else {
			clicks = false
		}
		// Parts sent after the title, each in its own sequence. Every
		// sequence but the last has d=0 so the terminal waits for the rest.
		type part struct{ kind, data string }
		var rest []part
		if body != "" {
			rest = append(rest, part{"body", encodeNotificationText(body)})
		}
		for chunk := range slices.Chunk(n.Icon, notifyMaxPayload) {
			rest = append(rest, part{"icon", base64.StdEncoding.EncodeToString(chunk)})
		}

		meta := []string{"i=" + id, "e=1"}
		if len(rest) > 0 {
			meta = append(meta, "d=0")
		}
		if clicks {
			meta = append(meta, "a=focus,report")
		}
		if n.OnlyWhenUnfocused {
			meta = append(meta, "o=unfocused")
		}
		switch n.Urgency {
		case UrgencyLow:
			meta = append(meta, "u=0")
		case UrgencyHigh:
			meta = append(meta, "u=2")
		case UrgencyNormal:
		}
		parts := make([]string, len(rest)+1)
		parts[0] = ansi.DesktopNotification(encodeNotificationText(title), meta...)
		for i, p := range rest {
			partMeta := []string{"i=" + id, "e=1", "p=" + p.kind}
			if i < len(rest)-1 {
				partMeta = append(partMeta, "d=0")
			}
			parts[i+1] = ansi.DesktopNotification(p.data, partMeta...)
		}
		seq = strings.Join(parts, "")
	default:
		return ""
	}

	switch {
	case env.Getenv("TMUX") != "":
		seq = ansi.TmuxPassthrough(seq)
	case env.Getenv("STY") != "":
		seq = ansi.ScreenPassthrough(seq, 768)
	}
	return seq
}

// cleanNotificationText makes s safe to put inside an escape sequence: tabs
// and line breaks become spaces, other control characters are dropped, and
// invalid UTF-8 becomes U+FFFD. With semicolons set, ";" becomes "," so it
// can't split the sequence's fields.
func cleanNotificationText(s string, semicolons bool) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			return ' '
		case unicode.IsControl(r):
			return -1
		case r == ';' && semicolons:
			return ','
		}
		return r
	}, s)
}

// encodeNotificationText cleans s, cuts it to the OSC 99 size limit on a rune
// boundary, and base64 encodes it.
func encodeNotificationText(s string) string {
	s = cleanNotificationText(s, false)
	if len(s) > notifyMaxPayload {
		cut := notifyMaxPayload
		for cut > 0 && !isRuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return base64.StdEncoding.EncodeToString([]byte(s))
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

// cleanNotificationID keeps only the characters OSC 99 allows in an ID.
func cleanNotificationID(id string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '_', r == '-', r == '+', r == '.':
			return r
		}
		return -1
	}, id)
}

// parseNotificationReply turns an OSC 99 reply from the terminal into a
// message, or returns nil if seq isn't one.
//
//	OSC 99 ; i=id ; ST                     clicked
//	OSC 99 ; i=id : p=? ; a=focus,report   answer to the support query
func parseNotificationReply(seq string) Msg {
	data, ok := strings.CutPrefix(seq, "\x1b]99;")
	if !ok {
		data, ok = strings.CutPrefix(seq, "\x9d99;")
	}
	if !ok {
		return nil
	}
	for _, st := range []string{"\x07", "\x1b\\", "\x9c"} {
		data = strings.TrimSuffix(data, st)
	}
	meta, payload, ok := strings.Cut(data, ";")
	if !ok {
		return nil
	}

	var id, kind string
	for kv := range strings.SplitSeq(meta, ":") {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "i":
			id = v
		case "p":
			kind = v
		}
	}

	switch kind {
	case "?":
		var clicks bool
		for kv := range strings.SplitSeq(payload, ":") {
			if k, v, _ := strings.Cut(kv, "="); k == "a" {
				clicks = strings.Contains(v, "report")
			}
		}
		return notificationQueryReplyMsg{clicks: clicks}
	case "":
		if id == "" {
			return nil
		}
		return NotificationClickedMsg{ID: id}
	}
	return nil
}

// notificationSupport returns the program's current notification support.
func (p *Program) notificationSupport() NotificationSupportMsg {
	return NotificationSupportMsg{
		Supported:     p.notifyProto != notifyNone,
		ReportsClicks: p.notifyProto == notifyOSC99 && p.notifyClicks && !p.disableInput && !inMultiplexer(p.environ),
	}
}

// startNotifyQuery asks the terminal how it shows notifications, once. When
// answer is set, the program gets a [NotificationSupportMsg] when the check
// ends, or right away if it already has.
func (p *Program) startNotifyQuery(answer bool) {
	p.notifyAnswer = p.notifyAnswer || answer
	switch p.notifyQuery {
	case notifyQueryIdle:
	case notifyQueryRunning:
		return
	case notifyQueryDone:
		if answer {
			go p.Send(p.notificationSupport())
		}
		return
	}
	if p.disableInput || p.disableRenderer ||
		!shouldQuerySynchronizedOutput(p.environ) || !canQueryNotifications(p.environ) {
		p.finishNotifyQuery()
		return
	}
	p.notifyQuery = notifyQueryRunning
	q := ansi.DesktopNotification("", "i="+notifyQueryID, "p=?")
	if p.notifyProto == notifyNone {
		q += ansi.RequestNameVersion
	}
	p.executeQuery(q)
	p.notifyTimer = time.AfterFunc(notifyQueryTimeout, func() {
		p.Send(notifyQueryTimeoutMsg{})
	})
}

// finishNotifyQuery ends the support check, sends the notifications held
// during it, and answers the program if it asked.
func (p *Program) finishNotifyQuery() {
	if p.notifyTimer != nil {
		p.notifyTimer.Stop()
		p.notifyTimer = nil
	}
	p.notifyQuery = notifyQueryDone
	pending := p.notifyPending
	p.notifyPending = nil
	for _, n := range pending {
		p.notify(n)
	}
	if p.notifyAnswer {
		go p.Send(p.notificationSupport())
	}
}

// resetNotifyQuery resets the support check without sending anything.
func (p *Program) resetNotifyQuery() {
	if p.notifyTimer != nil {
		p.notifyTimer.Stop()
	}
	p.notifyTimer, p.notifyQuery, p.notifyPending, p.notifyAnswer = nil, notifyQueryIdle, nil, false
}

// notifySupportChanged is called when a terminal reply picked a protocol.
func (p *Program) notifySupportChanged() {
	switch {
	case p.notifyQuery == notifyQueryRunning:
		p.finishNotifyQuery()
	case p.notifyAnswer:
		go p.Send(p.notificationSupport())
	}
}

// notify writes the escape sequence for n, unless it should be skipped. With
// no protocol known yet, n is held until the support check ends.
func (p *Program) notify(n Notification) {
	if p.notifyProto == notifyNone && p.notifyQuery != notifyQueryDone {
		p.notifyPending = append(p.notifyPending, n)
		p.startNotifyQuery(false)
		return
	}
	// OSC 99 checks focus on delivery, when our last report may be stale.
	if n.OnlyWhenUnfocused && p.notifyProto != notifyOSC99 && p.focusKnown && p.focused {
		return
	}
	p.notifyCount++
	id := notifyQueryID + "-" + strconv.Itoa(p.notifyCount)
	clicks := p.notificationSupport().ReportsClicks
	seq := notificationSequence(p.notifyProto, n, id, clicks, p.environ)
	if seq == "" {
		return
	}
	p.execute(seq)

	if userID := cleanNotificationID(n.ID); clicks && userID != "" {
		p.notifyMu.Lock()
		if !slices.Contains(p.notifyClickable, userID) {
			p.notifyClickable = append(p.notifyClickable, userID)
		}
		p.notifyMu.Unlock()
	}
}

// forgetClickableNotification stops tracking id once the user has clicked
// it: the terminal has already dismissed it, so there is nothing to close
// when the program lets go of the terminal, and keeping the ID would grow
// the list without bound in a long-running program.
func (p *Program) forgetClickableNotification(id string) {
	p.notifyMu.Lock()
	defer p.notifyMu.Unlock()
	p.notifyClickable = slices.DeleteFunc(p.notifyClickable, func(s string) bool {
		return s == id
	})
}

// closeClickableNotifications closes the notifications that would report a
// click. It's called before the program lets go of the terminal, because a
// click report arriving after that would be typed into the shell or into the
// process started by [ExecProcess].
func (p *Program) closeClickableNotifications() {
	p.notifyMu.Lock()
	defer p.notifyMu.Unlock()
	for _, id := range p.notifyClickable {
		p.execute(ansi.DesktopNotification("", "i="+id, "p=close"))
	}
	p.notifyClickable = nil
}
