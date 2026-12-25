package tui

import (
	"bytes"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
)

// Light gray text is unreadable on a light terminal unless its background is
// set too, and nothing tells us which kind the terminal is.
func TestFieldsAreReadableOnAnyBackground(t *testing.T) {
	ti := NewTextInput()
	ti.Prompt = "> "
	ti.SetValue("web01")
	if got := ti.View(); strings.Contains(got, "\x1b[37m") {
		t.Errorf("unfocused input sets a foreground only: %q", got)
	}

	ta := NewTextArea()
	ta.Prompt = ""
	ta.ShowLineNumbers = false
	ta.SetValue("web01")
	if got := ta.View(); strings.Contains(got, "\x1b[37mweb01") {
		t.Errorf("unfocused text area sets a foreground only: %q", got)
	}
	ta.Focus()
	if got := ta.View(); !strings.Contains(got, "\x1b[37;40mweb01") {
		t.Errorf("the cursor line should set both colors: %q", got)
	}
}

func TestKey(t *testing.T) {
	for want, k := range map[string]tea.KeyPressMsg{
		"esc":       {Code: tea.KeyEsc, Mod: tea.ModAlt},
		"enter":     {Code: tea.KeyEnter},
		"ctrl+d":    {Code: 'd', Mod: tea.ModCtrl},
		"shift+tab": {Code: tea.KeyTab, Mod: tea.ModShift},
		"G":         {Code: 'g', Mod: tea.ModShift, Text: "G"},
	} {
		if got := Key(k); got != want {
			t.Errorf("Key(%+v) = %q, want %q", k, got, want)
		}
	}
}

func TestColorProfile(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		want colorprofile.Profile
	}{
		{"not a terminal", nil, colorprofile.NoTTY},
		{"terminal", map[string]string{"TTY_FORCE": "1"}, colorprofile.ANSI256},
		{"NO_COLOR=1", map[string]string{"TTY_FORCE": "1", "NO_COLOR": "1"}, colorprofile.ASCII},
		{"NO_COLOR with any value", map[string]string{"TTY_FORCE": "1", "NO_COLOR": "yes"}, colorprofile.ASCII},
		{"CLICOLOR=0", map[string]string{"TTY_FORCE": "1", "CLICOLOR": "0"}, colorprofile.ASCII},
		{"CLICOLOR=0, forced on", map[string]string{"TTY_FORCE": "1", "CLICOLOR": "0", "CLICOLOR_FORCE": "1"}, colorprofile.ANSI256},
		{"dumb terminal", map[string]string{"TTY_FORCE": "1", "TERM": "dumb"}, colorprofile.NoTTY},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, k := range []string{"TTY_FORCE", "NO_COLOR", "CLICOLOR", "CLICOLOR_FORCE", "COLORTERM", "TMUX", "WT_SESSION", "GOOGLE_CLOUD_SHELL"} {
				t.Setenv(k, "")
			}
			t.Setenv("TERM", "xterm-256color")
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if got := ColorProfile(&bytes.Buffer{}); got != tc.want {
				t.Errorf("ColorProfile = %v, want %v", got, tc.want)
			}
		})
	}
}
