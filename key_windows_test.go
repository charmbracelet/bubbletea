//go:build windows
// +build windows

package tea

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/erikgeiser/coninput"
)

func TestKeyEventMsgsIgnoresModifierKeys(t *testing.T) {
	for _, code := range []coninput.VirtualKeyCode{
		coninput.VK_SHIFT,
		coninput.VK_LSHIFT,
		coninput.VK_RSHIFT,
		coninput.VK_CONTROL,
		coninput.VK_LCONTROL,
		coninput.VK_RCONTROL,
		coninput.VK_MENU,
		coninput.VK_LMENU,
		coninput.VK_RMENU,
		coninput.VK_LWIN,
		coninput.VK_RWIN,
	} {
		t.Run(fmt.Sprintf("0x%02x", code), func(t *testing.T) {
			event := coninput.KeyEventRecord{
				KeyDown:        true,
				RepeatCount:    1,
				VirtualKeyCode: code,
			}
			if msgs := keyEventMsgs(event); len(msgs) != 0 {
				t.Fatalf("expected no messages for modifier key, got %#v", msgs)
			}
		})
	}
}

func TestKeyEventMsgsPreservesCtrlEnter(t *testing.T) {
	event := coninput.KeyEventRecord{
		KeyDown:         true,
		RepeatCount:     1,
		VirtualKeyCode:  coninput.VK_RETURN,
		Char:            '\n',
		ControlKeyState: coninput.LEFT_CTRL_PRESSED,
	}
	want := []Msg{KeyMsg{Type: KeyEnter}}
	if got := keyEventMsgs(event); !reflect.DeepEqual(got, want) {
		t.Fatalf("expected %#v, got %#v", want, got)
	}
}
