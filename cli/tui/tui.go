// Package tui holds what cinc's full-screen views share: text fields that
// are readable on any terminal background, the names of keys, and the
// terminal's color support.
package tui

import (
	"io"
	"os"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
)

// The bubbles defaults assume a dark background, and finding out which one
// the terminal has takes a query that some terminals never answer. The two
// constructors below therefore leave text in the terminal's own foreground
// color, unless they also set the background.

// NewTextInput returns a single-line input.
func NewTextInput() textinput.Model {
	ti := textinput.New()
	s := ti.Styles()
	s.Focused.Prompt = lipgloss.NewStyle()
	s.Blurred.Prompt = lipgloss.NewStyle()
	s.Blurred.Text = lipgloss.NewStyle()
	s.Cursor.Color = nil
	ti.SetStyles(s)
	return ti
}

// NewTextArea returns a multi-line input.
func NewTextArea() textarea.Model {
	ta := textarea.New()
	s := ta.Styles()
	s.Focused.CursorLine = s.Focused.CursorLine.Foreground(lipgloss.Color("7"))
	s.Focused.CursorLineNumber = lipgloss.NewStyle()
	s.Blurred.CursorLine = lipgloss.NewStyle()
	s.Blurred.Text = lipgloss.NewStyle()
	s.Cursor.Color = nil
	ta.SetStyles(s)
	return ta
}

// Key names a keypress, such as "enter" or "ctrl+d", leaving out Alt. Esc
// pressed twice in quick succession arrives as a single Alt+Esc, which has to
// work as Esc.
func Key(k tea.KeyPressMsg) string {
	k.Mod &^= tea.ModAlt
	return k.String()
}

// ColorProfile reports which colors can be written to w. It turns color off
// for any non-empty NO_COLOR and for CLICOLOR=0, which colorprofile does not:
// it reads NO_COLOR as a boolean and ignores a CLICOLOR of 0.
func ColorProfile(w io.Writer) colorprofile.Profile {
	p := colorprofile.Detect(w, os.Environ())
	force := os.Getenv("CLICOLOR_FORCE")
	forced := force != "" && force != "0"
	if os.Getenv("NO_COLOR") != "" || os.Getenv("CLICOLOR") == "0" && !forced {
		return min(p, colorprofile.ASCII)
	}
	return p
}
