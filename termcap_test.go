package tea

import "testing"

func TestReportsTrueColor(t *testing.T) {
	for capability, want := range map[string]bool{
		"RGB":          true,
		"RGB=8":        true, // xterm with direct color
		"RGB=8/8/8":    true, // WezTerm
		"RGB=10/10/10": true,
		"Tc":           true,
		"Tc=1":         true,  // WezTerm
		"RGB=-1":       false, // xterm without direct color
		"RGB=1":        false,
		"RGB=5/6/5":    false,
		"Co=256":       false,
		"TN=RGB":       false,
		"":             false,
	} {
		if got := reportsTrueColor(capability); got != want {
			t.Errorf("reportsTrueColor(%q) = %v, want %v", capability, got, want)
		}
	}
}
