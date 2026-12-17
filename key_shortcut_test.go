package tea

import "testing"

func TestKeyShortcut(t *testing.T) {
	tests := []struct {
		name string
		key  Key
		want string
	}{
		{"kitty alternate key", Key{Code: '/', ShiftedCode: '?', Mod: ModAlt | ModShift}, "alt+?"},
		{"legacy terminal", Key{Code: '?', Mod: ModAlt}, "alt+?"},
		{"unreported alternate key", Key{Code: '/', Mod: ModAlt | ModShift}, "alt+shift+/"},
		{"modified key with text", Key{Code: '/', ShiftedCode: '?', Mod: ModCtrl | ModAlt | ModShift, Text: "?"}, "ctrl+alt+?"},
		{"non-ASCII symbol", Key{Code: 'e', ShiftedCode: '€', BaseCode: 'e', Mod: ModAlt | ModShift}, "alt+€"},
		{"shifted digit", Key{Code: '&', ShiftedCode: '1', Mod: ModAlt | ModShift}, "alt+1"},
		{"shifted letter", Key{Code: 'a', ShiftedCode: 'A', Mod: ModCtrl | ModShift}, "ctrl+shift+a"},
		{"function key", Key{Code: KeyF1, Mod: ModShift}, "shift+f1"},
		{"plain text", Key{Code: '?', Text: "?"}, "?"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.key.Shortcut(); got != test.want {
				t.Errorf("Shortcut() = %q, want %q", got, test.want)
			}
		})
	}

	key := Key{Code: '/', ShiftedCode: '?', Mod: ModAlt | ModShift}
	if got := key.Keystroke(); got != "alt+shift+/" {
		t.Errorf("Keystroke() = %q, want alt+shift+/", got)
	}
}
