package tea

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
)

func TestNotifyProtocolFromEnv(t *testing.T) {
	for name, tc := range map[string]struct {
		env  []string
		want notifyProtocol
	}{
		"nothing":                 {nil, notifyNone},
		"xterm":                   {[]string{"TERM=xterm-256color"}, notifyNone},
		"linux console":           {[]string{"TERM=linux"}, notifyNone},
		"apple terminal":          {[]string{"TERM_PROGRAM=Apple_Terminal"}, notifyNone},
		"kitty TERM":              {[]string{"TERM=xterm-kitty"}, notifyOSC99},
		"kitty in tmux":           {[]string{"TERM=tmux-256color", "TERM_PROGRAM=tmux", "TMUX=/tmp/x", "KITTY_WINDOW_ID=1"}, notifyOSC99},
		"ghostty":                 {[]string{"TERM=xterm-ghostty", "TERM_PROGRAM=ghostty"}, notifyOSC777},
		"ghostty over ssh":        {[]string{"TERM=xterm-ghostty"}, notifyOSC777},
		"wezterm":                 {[]string{"TERM=xterm-256color", "TERM_PROGRAM=WezTerm"}, notifyOSC777},
		"foot":                    {[]string{"TERM=foot"}, notifyOSC777},
		"foot extra":              {[]string{"TERM=foot-extra"}, notifyOSC777},
		"urxvt":                   {[]string{"TERM=rxvt-unicode-256color"}, notifyOSC777},
		"vte":                     {[]string{"TERM=xterm-256color", "VTE_VERSION=7600"}, notifyOSC777},
		"iterm2":                  {[]string{"TERM_PROGRAM=iTerm.app"}, notifyOSC9},
		"iterm2 over ssh":         {[]string{"LC_TERMINAL=iTerm2"}, notifyOSC9},
		"windows terminal":        {[]string{"WT_SESSION=abc"}, notifyOSC777},
		"kitty beats iterm":       {[]string{"TERM=xterm-kitty", "LC_TERMINAL=iTerm2"}, notifyOSC99},
		"mixed-case kitty TERM":   {[]string{"TERM=xterm-Kitty"}, notifyOSC99},
		"mixed-case ghostty prog": {[]string{"TERM_PROGRAM=Ghostty"}, notifyOSC777},
		"lowercase wezterm prog":  {[]string{"TERM_PROGRAM=wezterm"}, notifyOSC777},
		"lowercase iterm2 term":   {[]string{"LC_TERMINAL=iterm2"}, notifyOSC9},
	} {
		t.Run(name, func(t *testing.T) {
			if got := notifyProtocolFromEnv(uv.Environ(tc.env)); got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestNotifyProtocolFromVersion(t *testing.T) {
	for name, want := range map[string]notifyProtocol{
		"kitty(0.40.0)":    notifyOSC99,
		"WezTerm 20240203": notifyOSC777,
		"ghostty 1.1.0":    notifyOSC777,
		"foot(1.20.0)":     notifyOSC777,
		"iTerm2 3.5.0":     notifyOSC9,
		"XTerm(390)":       notifyNone,
		"tmux 3.4":         notifyNone,
		"":                 notifyNone,
	} {
		if got := notifyProtocolFromVersion(name); got != want {
			t.Errorf("%q: got %d, want %d", name, got, want)
		}
	}
}

func TestNotificationSequence(t *testing.T) {
	build := Notification{Title: "Build finished", Body: "3 tests failed"}
	for name, tc := range map[string]struct {
		proto  notifyProtocol
		n      Notification
		clicks bool
		env    []string
		want   string
	}{
		"osc9": {
			proto: notifyOSC9, n: build,
			want: "\x1b]9;Build finished: 3 tests failed\a",
		},
		"osc9 title only": {
			proto: notifyOSC9, n: Notification{Title: "Done"},
			want: "\x1b]9;Done\a",
		},
		"osc9 body only": {
			proto: notifyOSC9, n: Notification{Body: "Done"},
			want: "\x1b]9;Done\a",
		},
		"osc777": {
			proto: notifyOSC777, n: build,
			want: "\x1b]777;notify;Build finished;3 tests failed\a",
		},
		"osc777 body only": {
			proto: notifyOSC777, n: Notification{Body: "Done"},
			want: "\x1b]777;notify;Done;\a",
		},
		"osc99": {
			proto: notifyOSC99, n: build,
			want: "\x1b]99;i=bubbletea-1:e=1:d=0;QnVpbGQgZmluaXNoZWQ=\a" +
				"\x1b]99;i=bubbletea-1:e=1:p=body;MyB0ZXN0cyBmYWlsZWQ=\a",
		},
		"osc99 title only": {
			proto: notifyOSC99, n: Notification{Title: "Done"},
			want: "\x1b]99;i=bubbletea-1:e=1;RG9uZQ==\a",
		},
		"osc99 all options": {
			proto: notifyOSC99, clicks: true,
			n:    Notification{Title: "Done", ID: "job-7", OnlyWhenUnfocused: true, Urgency: UrgencyHigh},
			want: "\x1b]99;i=job-7:e=1:a=focus,report:o=unfocused:u=2;RG9uZQ==\a",
		},
		"osc99 icon": {
			proto: notifyOSC99,
			n:     Notification{Title: "Done", Body: "ok", Icon: []byte("png")},
			want: "\x1b]99;i=bubbletea-1:e=1:d=0;RG9uZQ==\a" +
				"\x1b]99;i=bubbletea-1:e=1:p=body:d=0;b2s=\a" +
				"\x1b]99;i=bubbletea-1:e=1:p=icon;cG5n\a",
		},
		"osc99 icon without body": {
			proto: notifyOSC99,
			n:     Notification{Title: "Done", Icon: []byte("png")},
			want: "\x1b]99;i=bubbletea-1:e=1:d=0;RG9uZQ==\a" +
				"\x1b]99;i=bubbletea-1:e=1:p=icon;cG5n\a",
		},
		"osc777 ignores icon": {
			proto: notifyOSC777, n: Notification{Title: "Done", Icon: []byte("png")},
			want: "\x1b]777;notify;Done;\a",
		},
		"osc99 low urgency": {
			proto: notifyOSC99,
			n:     Notification{Title: "Done", Urgency: UrgencyLow},
			want:  "\x1b]99;i=bubbletea-1:e=1:u=0;RG9uZQ==\a",
		},
		"osc99 clicks need an ID": {
			proto: notifyOSC99, clicks: true, n: Notification{Title: "Done"},
			want: "\x1b]99;i=bubbletea-1:e=1;RG9uZQ==\a",
		},
		"osc99 ID is cleaned": {
			proto: notifyOSC99, clicks: true, n: Notification{Title: "Done", ID: "a:b;c=d\x1b"},
			want: "\x1b]99;i=abcd:e=1:a=focus,report;RG9uZQ==\a",
		},
		"tmux": {
			proto: notifyOSC9, n: Notification{Title: "Done"}, env: []string{"TMUX=/tmp/tmux-1000/default,1,0"},
			want: "\x1bPtmux;\x1b\x1b]9;Done\a\x1b\\",
		},
		"screen": {
			proto: notifyOSC777, n: Notification{Title: "Done"}, env: []string{"STY=1.pts-0"},
			want: "\x1bP\x1b]777;notify;Done;\a\x1b\\",
		},
		"unsupported": {proto: notifyNone, n: build, want: ""},
		"empty":       {proto: notifyOSC9, n: Notification{}, want: ""},
		"osc9 control only": {
			proto: notifyOSC9, n: Notification{Title: "\x1b\a", Body: "\x00"}, want: "",
		},
		"osc777 control only": {
			proto: notifyOSC777, n: Notification{Title: "\x1b\a", Body: "\x00"}, want: "",
		},
		"osc99 control only": {
			proto: notifyOSC99, n: Notification{Title: "\x1b\a", Body: "\x00"}, want: "",
		},
		"osc9 control title, real body": {
			proto: notifyOSC9, n: Notification{Title: "\x1b\a", Body: "Done"},
			want: "\x1b]9;Done\a",
		},
		"osc777 control title, real body": {
			proto: notifyOSC777, n: Notification{Title: "\x1b\a", Body: "Done"},
			want: "\x1b]777;notify;Done;\a",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := notificationSequence(tc.proto, tc.n, "bubbletea-1", tc.clicks, uv.Environ(tc.env))
			if got != tc.want {
				t.Errorf("\ngot  %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestNotificationEscaping(t *testing.T) {
	evil := Notification{
		Title: "a;b\x1b]0;pwned\a",
		Body:  "line1\nline2\u009b31m\xff\x07;end",
	}
	for name, tc := range map[string]struct {
		proto notifyProtocol
		want  string
	}{
		"osc9":   {notifyOSC9, "\x1b]9;a,b]0,pwned: line1 line231m\ufffd,end\a"},
		"osc777": {notifyOSC777, "\x1b]777;notify;a,b]0,pwned;line1 line231m\ufffd,end\a"},
		// "a;b]0;pwned" and "line1 line231m\ufffd;end", base64 encoded.
		"osc99": {notifyOSC99, "\x1b]99;i=x:e=1:d=0;YTtiXTA7cHduZWQ=\a\x1b]99;i=x:e=1:p=body;bGluZTEgbGluZTIzMW3vv707ZW5k\a"},
	} {
		t.Run(name, func(t *testing.T) {
			got := notificationSequence(tc.proto, evil, "x", false, nil)
			if got != tc.want {
				t.Errorf("\ngot  %q\nwant %q", got, tc.want)
			}
			// Only the sequence's own introducers and terminators may be
			// control characters.
			inner := strings.TrimSuffix(got, "\a")
			inner = strings.ReplaceAll(inner, "\a\x1b]99;", "")
			inner = strings.TrimPrefix(inner, "\x1b]")
			if strings.ContainsAny(inner, "\x1b\a\n\u009b") {
				t.Errorf("control characters leaked: %q", got)
			}
		})
	}
}

func BenchmarkNotificationIcon(b *testing.B) {
	for _, tc := range []struct {
		name string
		size int
	}{
		{"none", 0},
		{"small", 4 << 10},
		{"large", 192 << 10},
	} {
		b.Run(tc.name, func(b *testing.B) {
			n := Notification{Title: "Build", Body: "Done", Icon: make([]byte, tc.size)}
			b.ReportAllocs()
			for b.Loop() {
				notificationSequence(notifyOSC99, n, "x", false, nil)
			}
		})
	}
}

func TestSendNotificationKeepsIcon(t *testing.T) {
	// Reuse the same encoding buffer for two notifications before either
	// command runs, then reuse it again while the second message is pending.
	var buf bytes.Buffer
	buf.WriteString("one")
	first := SendNotification(Notification{Title: "First", Icon: buf.Bytes()})
	buf.Reset()
	buf.WriteString("two")
	second := SendNotification(Notification{Title: "Second", Icon: buf.Bytes()})()
	buf.Reset()
	buf.WriteString("new")

	for _, tc := range []struct {
		msg  Msg
		want string
	}{
		{first(), "one"},
		{second, "two"},
	} {
		n := Notification(tc.msg.(notificationMsg))
		got := notificationSequence(notifyOSC99, n, "x", false, nil)
		want := "p=icon;" + base64.StdEncoding.EncodeToString([]byte(tc.want)) + "\a"
		if !strings.HasSuffix(got, want) {
			t.Errorf("%s: got %q, want icon suffix %q", n.Title, got, want)
		}
	}
}

func TestNotificationIconChunks(t *testing.T) {
	icon := bytes.Repeat([]byte{0xff}, notifyMaxPayload*2+1)
	got := notificationSequence(notifyOSC99, Notification{Title: "Done", Icon: icon}, "x", false, nil)

	full := base64.StdEncoding.EncodeToString(icon[:notifyMaxPayload])
	last := base64.StdEncoding.EncodeToString(icon[notifyMaxPayload*2:])
	want := "\x1b]99;i=x:e=1:d=0;RG9uZQ==\a" +
		"\x1b]99;i=x:e=1:p=icon:d=0;" + full + "\a" +
		"\x1b]99;i=x:e=1:p=icon:d=0;" + full + "\a" +
		"\x1b]99;i=x:e=1:p=icon;" + last + "\a"
	if got != want {
		t.Errorf("icon not sent in %d byte chunks:\ngot  %q\nwant %q", notifyMaxPayload, got, want)
	}
}

func TestNotificationPayloadLimit(t *testing.T) {
	long := strings.Repeat("é", notifyMaxPayload) // 2 bytes per rune
	got := encodeNotificationText(long)
	if want := encodeNotificationText(strings.Repeat("é", notifyMaxPayload/2)); got != want {
		t.Errorf("payload not cut at %d bytes on a rune boundary", notifyMaxPayload)
	}
}

func TestParseNotificationReply(t *testing.T) {
	for name, tc := range map[string]struct {
		in   string
		want Msg
	}{
		"click BEL":        {"\x1b]99;i=job-7;\a", NotificationClickedMsg{ID: "job-7"}},
		"click ST":         {"\x1b]99;i=job-7;\x1b\\", NotificationClickedMsg{ID: "job-7"}},
		"click 8-bit":      {"\x9d99;i=job-7;\x9c", NotificationClickedMsg{ID: "job-7"}},
		"button click":     {"\x1b]99;i=job-7;2\a", NotificationClickedMsg{ID: "job-7"}},
		"close":            {"\x1b]99;i=job-7:p=close;\a", nil},
		"close untracked":  {"\x1b]99;i=job-7:p=close;untracked\a", nil},
		"query, clicks":    {"\x1b]99;i=bubbletea:p=?;a=focus,report:o=always,unfocused:p=title,body:c=1\x1b\\", notificationQueryReplyMsg{clicks: true}},
		"query, no clicks": {"\x1b]99;i=bubbletea:p=?;a=focus:p=title,body\x1b\\", notificationQueryReplyMsg{}},
		"other payload":    {"\x1b]99;i=job-7:p=alive;\a", nil},
		"other OSC":        {"\x1b]9;hi\a", nil},
		"OSC 999":          {"\x1b]999;i=x;\a", nil},
		"no fields":        {"\x1b]99;\a", nil},
		"click, no ID":     {"\x1b]99;;\a", nil},
		"click, empty ID":  {"\x1b]99;i=;\a", nil},
	} {
		t.Run(name, func(t *testing.T) {
			if got := parseNotificationReply(tc.in); got != tc.want {
				t.Errorf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestTranslateNotificationReply(t *testing.T) {
	var p Program
	if got := p.translateInputEvent(uv.UnknownOscEvent("\x1b]99;i=job-7;\x1b\\")); got != (NotificationClickedMsg{ID: "job-7"}) {
		t.Errorf("got %#v", got)
	}
	other := uv.UnknownOscEvent("\x1b]1337;foo\a")
	if got := p.translateInputEvent(other); got != other {
		t.Errorf("unknown OSC changed: %#v", got)
	}
}

type notifyModel struct {
	cmds        []Cmd
	support     []NotificationSupportMsg
	waitSupport bool // quit on NotificationSupportMsg instead of after cmds
	reportFocus bool
}

// reportFocusMsg sets View.ReportFocus in notifyModel.
type reportFocusMsg bool

func (m *notifyModel) Init() Cmd {
	if m.waitSupport {
		return Sequence(m.cmds...)
	}
	return Sequence(append(m.cmds, Quit)...)
}

func (m *notifyModel) Update(msg Msg) (Model, Cmd) {
	switch msg := msg.(type) {
	case NotificationSupportMsg:
		m.support = append(m.support, msg)
		if m.waitSupport {
			return m, Quit
		}
	case reportFocusMsg:
		m.reportFocus = bool(msg)
	}
	return m, nil
}

func (m *notifyModel) View() View {
	v := NewView("hi")
	v.ReportFocus = m.reportFocus
	return v
}

func runNotifyModel(t *testing.T, m *notifyModel, env []string) string {
	t.Helper()
	var out bytes.Buffer
	p := NewProgram(m,
		WithInput(&bytes.Buffer{}),
		WithOutput(&out),
		WithEnvironment(env),
	)
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func runNotifyProgram(t *testing.T, env []string, cmds ...Cmd) string {
	t.Helper()
	return runNotifyModel(t, &notifyModel{cmds: cmds}, env)
}

func TestProgramNotify(t *testing.T) {
	t.Parallel()
	focus := func() Msg { return FocusMsg{} }
	blur := func() Msg { return BlurMsg{} }
	reportOn := func() Msg { return reportFocusMsg(true) }
	reportOff := func() Msg { return reportFocusMsg(false) }
	unfocused := SendNotification(Notification{Title: "Done", OnlyWhenUnfocused: true})
	const osc9 = "\x1b]9;Done\a"

	for name, tc := range map[string]struct {
		env  []string
		cmds []Cmd
		want bool
	}{
		"supported":                  {[]string{"TERM_PROGRAM=iTerm.app"}, []Cmd{Notify("Done", "")}, true},
		"unsupported":                {[]string{"TERM=xterm"}, []Cmd{Notify("Done", "")}, false},
		"unfocused, focus known":     {[]string{"TERM_PROGRAM=iTerm.app"}, []Cmd{reportOn, focus, unfocused}, false},
		"unfocused, blurred":         {[]string{"TERM_PROGRAM=iTerm.app"}, []Cmd{reportOn, blur, unfocused}, true},
		"unfocused, focus unsure":    {[]string{"TERM_PROGRAM=iTerm.app"}, []Cmd{unfocused}, true},
		"unfocused, reporting off":   {[]string{"TERM_PROGRAM=iTerm.app"}, []Cmd{focus, unfocused}, true},
		"unfocused, reporting ended": {[]string{"TERM_PROGRAM=iTerm.app"}, []Cmd{reportOn, focus, reportOff, unfocused}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out := runNotifyProgram(t, tc.env, tc.cmds...)
			if got := strings.Contains(out, osc9); got != tc.want {
				t.Errorf("notification sent = %v, want %v; output %q", got, tc.want, out)
			}
		})
	}
}

func TestProgramNotifyKittyChecksFocus(t *testing.T) {
	t.Parallel()
	out := runNotifyProgram(t, []string{"TERM=xterm-kitty"},
		func() Msg { return reportFocusMsg(true) },
		func() Msg { return FocusMsg{} },
		SendNotification(Notification{Title: "Done", OnlyWhenUnfocused: true}),
	)
	if !strings.Contains(out, ":o=unfocused;RG9uZQ==\a") {
		t.Errorf("want Kitty to check focus when the notification arrives; output %q", out)
	}
}

func TestProgramNotifyHeldUntilReply(t *testing.T) {
	t.Parallel()
	version := func() Msg { return TerminalVersionMsg{Name: "WezTerm 20240203"} }
	out := runNotifyProgram(t, []string{"TERM=xterm"}, Notify("Done", ""), version)
	const osc777 = "\x1b]777;notify;Done;\a"
	query := strings.Index(out, "\x1b]99;i=bubbletea:p=?;\a\x1b[>q")
	if sent := strings.Index(out, osc777); query < 0 || sent < query {
		t.Errorf("want the query, then the held notification; output %q", out)
	}
}

func TestProgramNotificationSupportMsg(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		env  []string
		want NotificationSupportMsg
	}{
		"kitty":       {[]string{"TERM=xterm-kitty"}, NotificationSupportMsg{Supported: true, ReportsClicks: true}},
		"kitty, tmux": {[]string{"TERM=xterm-kitty", "TMUX=x"}, NotificationSupportMsg{Supported: true}},
		"iterm2":      {[]string{"TERM_PROGRAM=iTerm.app"}, NotificationSupportMsg{Supported: true}},
		"xterm":       {[]string{"TERM=xterm"}, NotificationSupportMsg{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := &notifyModel{cmds: []Cmd{RequestNotificationSupport}, waitSupport: true}
			runNotifyModel(t, m, tc.env)
			if len(m.support) != 1 || m.support[0] != tc.want {
				t.Errorf("got %#v, want [%#v]", m.support, tc.want)
			}
		})
	}
}

func TestProgramNoNotificationSupportMsgUnasked(t *testing.T) {
	t.Parallel()
	m := &notifyModel{cmds: []Cmd{Notify("Done", "")}}
	runNotifyModel(t, m, []string{"TERM=xterm-kitty"})
	if len(m.support) != 0 {
		t.Errorf("got %#v, want none", m.support)
	}
}

func TestProgramNotificationQuery(t *testing.T) {
	t.Parallel()
	const query = "\x1b]99;i=bubbletea:p=?;\a"
	request := RequestNotificationSupport
	notify := Notify("Done", "")
	for name, tc := range map[string]struct {
		env       []string
		cmds      []Cmd
		wantQuery bool
		wantXTVer bool
	}{
		"never notifies":            {[]string{"TERM=xterm"}, nil, false, false},
		"unknown terminal, notify":  {[]string{"TERM=xterm"}, []Cmd{notify}, true, true},
		"unknown terminal, request": {[]string{"TERM=xterm"}, []Cmd{request}, true, true},
		"known terminal, notify":    {[]string{"TERM_PROGRAM=WezTerm"}, []Cmd{notify}, false, false},
		"known terminal, request":   {[]string{"TERM_PROGRAM=WezTerm"}, []Cmd{request}, true, false},
		"asked twice":               {[]string{"TERM=xterm"}, []Cmd{request, notify, request}, true, true},
		"linux console":             {[]string{"TERM=linux"}, []Cmd{request}, false, false},
		"tmux":                      {[]string{"TERM=tmux-256color", "TMUX=x"}, []Cmd{request}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out := runNotifyProgram(t, tc.env, tc.cmds...)
			if got := strings.Count(out, query); got > 1 || (got == 1) != tc.wantQuery {
				t.Errorf("OSC 99 query sent %d times, want %v", got, tc.wantQuery)
			}
			if got := strings.Contains(out, query+"\x1b[>q"); got != tc.wantXTVer {
				t.Errorf("XTVERSION query sent = %v, want %v", got, tc.wantXTVer)
			}
		})
	}
}

func TestProgramClosesClickableNotifications(t *testing.T) {
	t.Parallel()
	out := runNotifyProgram(t, []string{"TERM=xterm-kitty"},
		SendNotification(Notification{Title: "Done", ID: "job-7"}),
		SendNotification(Notification{Title: "Again", ID: "job-7"}),
		Notify("No ID", ""),
	)
	const closeSeq = "\x1b]99;i=job-7:p=close;\a"
	sent := strings.Index(out, "\x1b]99;i=job-7:e=1:a=focus,report;")
	closed := strings.Index(out, closeSeq)
	if sent < 0 || closed < sent {
		t.Fatalf("want the notification sent, then closed; output %q", out)
	}
	if n := strings.Count(out, "p=close"); n != 1 {
		t.Errorf("got %d close requests, want 1", n)
	}
}
