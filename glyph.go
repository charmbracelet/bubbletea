package tea

import "github.com/charmbracelet/x/ansi"

// GlyphMsg is sent when the terminal replies to a Glyph Protocol request,
// such as [ansi.RequestGlyphSupport] or a registration made with
// [ansi.RegisterGlyph]. Send those requests with [Raw].
//
// See: https://github.com/raphamorim/rio/blob/main/specs/glyph-protocol.md
type GlyphMsg struct {
	ansi.GlyphResponse
}
