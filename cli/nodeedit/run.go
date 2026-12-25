package nodeedit

import (
	"os"

	tea "charm.land/bubbletea/v2"
	cinc "github.com/cinc-project/cinc-api"

	"github.com/cinc-project/cinc-cli/cli/jsoneditor"
	"github.com/cinc-project/cinc-cli/cli/tui"
)

// Run drives the node-edit form as a standalone full-screen program. It
// returns the edited node and whether it differs from the input. A cancelled
// edit returns an error.
func Run(node *cinc.Node) (*cinc.Node, bool, error) {
	if !jsoneditor.HaveTerminal() {
		return nil, false, jsoneditor.ErrNoTerminal
	}
	m, err := New(node)
	if err != nil {
		return nil, false, err
	}
	final, err := tea.NewProgram(runner{m: m}, tea.WithColorProfile(tui.ColorProfile(os.Stdout))).Run()
	if err != nil {
		return nil, false, jsoneditor.RunFailed(err)
	}
	r := final.(runner)
	if r.m.aborted {
		return nil, false, jsoneditor.ErrAborted
	}
	return r.m.result, r.m.changed, nil
}

// runner adapts the form Model to a standalone tea.Program, quitting once
// the user saves or cancels.
type runner struct{ m Model }

func (r runner) Init() tea.Cmd { return r.m.Init() }

func (r runner) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	r.m, cmd = r.m.Update(msg)
	if r.m.finished {
		return r, tea.Quit
	}
	return r, cmd
}

func (r runner) View() tea.View {
	v := tea.NewView(r.m.View())
	v.AltScreen = true
	return v
}
