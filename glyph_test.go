package tea

import (
	"reflect"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

func TestTranslateGlyph(t *testing.T) {
	cases := map[string]struct {
		in   uv.Event
		want Msg
	}{
		"support": {
			in:   uv.UnknownApcEvent("\x1b_25a1;s;fmt=vg,glyf\x1b\\"),
			want: GlyphMsg{ansi.GlyphResponse{Verb: 's', Formats: []string{"vg", "glyf"}}},
		},
		"register error": {
			in: uv.UnknownApcEvent("\x1b_25a1;r;cp=100000;status=1;reason=malformed_payload\x1b\\"),
			want: GlyphMsg{ansi.GlyphResponse{
				Verb: 'r', Codepoint: 0x100000, Status: "1", Reason: "malformed_payload",
			}},
		},
		"other apc": {
			in:   uv.UnknownApcEvent("\x1b_Ttest\x1b\\"),
			want: uv.UnknownApcEvent("\x1b_Ttest\x1b\\"),
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var p Program
			if got := p.translateInputEvent(c.in); !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %#v, want %#v", got, c.want)
			}
		})
	}
}
