package jsoneditor

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func press(m Model, t rune) Model { m, _ = m.Update(tea.KeyPressMsg{Code: t}); return m }
func down(m Model) Model          { return press(m, tea.KeyDown) }
func tab(m Model) Model           { return press(m, tea.KeyTab) }
func runeKey(m Model, r rune) Model {
	m, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	return m
}

// commit saves a structural edit. Structural mode commits immediately on
// Ctrl-D — no preview to confirm.
func commit(m Model) Model { return ctrlD(m) }

func TestStructuralEditScalarValue(t *testing.T) {
	m := New([]byte(`{"name":"web01"}`), func([]byte) error { return nil })
	m = down(m)  // key[0] -> scalar[0]
	m = enter(m) // begin inline edit of the value
	m.input.SetValue(`"web99"`)
	m = enter(m) // apply
	m = commit(m)
	if got := string(m.Committed()); !strings.Contains(got, `"name": "web99"`) {
		t.Errorf("scalar edit not committed, got %q", got)
	}
}

func TestStructuralEditKey(t *testing.T) {
	m := New([]byte(`{"name":"web01"}`), func([]byte) error { return nil })
	m = enter(m) // begin inline edit of the key
	m.input.SetValue("host")
	m = enter(m) // apply
	m = commit(m)
	if got := string(m.Committed()); !strings.Contains(got, `"host": "web01"`) {
		t.Errorf("key rename not committed, got %q", got)
	}
}

func TestStructuralRejectsInvalidScalar(t *testing.T) {
	m := New([]byte(`{"port":80}`), func([]byte) error { return nil })
	m = down(m)
	m = enter(m)
	m.input.SetValue(`not json`)
	m = enter(m) // apply -> should fail and keep editing
	if m.state != stInlineEdit {
		t.Fatalf("invalid scalar should keep editing, state=%v", m.state)
	}
	if m.errMsg == "" {
		t.Error("expected an inline error for invalid JSON")
	}
}

// A top-level scalar document has no parent container, so pressing 'a' (add
// sibling) must be a no-op rather than panicking on an empty path slice.
func TestStructuralAddOnScalarRootIsNoOp(t *testing.T) {
	m := New([]byte(`"hello"`), func([]byte) error { return nil })
	m = runeKey(m, 'a') // must not panic
	m = commit(m)
	if got := strings.TrimSpace(string(m.Committed())); got != `"hello"` {
		t.Errorf("scalar root should be unchanged, got %q", got)
	}
}

func TestStructuralAddMember(t *testing.T) {
	m := New([]byte(`{"a":1}`), func([]byte) error { return nil })
	m = runeKey(m, 'a') // add sibling member after "a"
	m = commit(m)
	got := string(m.Committed())
	if !strings.Contains(got, `"a": 1`) || !strings.Contains(got, `"newKey": null`) {
		t.Errorf("add member not committed, got %q", got)
	}
}

func TestStructuralDeleteMember(t *testing.T) {
	m := New([]byte(`{"a":1,"b":2}`), func([]byte) error { return nil })
	m = runeKey(m, 'd') // delete "a"
	m = commit(m)
	got := string(m.Committed())
	if strings.Contains(got, `"a"`) {
		t.Errorf("deleted key still present, got %q", got)
	}
	if !strings.Contains(got, `"b": 2`) {
		t.Errorf("surviving key missing, got %q", got)
	}
}

func TestStructuralEditWholeObjectBlock(t *testing.T) {
	m := New([]byte(`{"o":{"x":1}}`), func([]byte) error { return nil })
	m = down(m)  // key[0] -> block[0] (the object)
	m = enter(m) // objects still open as a whole-block edit
	if m.state != stBlockEdit {
		t.Fatalf("expected block edit, state=%v", m.state)
	}
	m.textarea.SetValue(`{"y":2,"z":3}`)
	m = ctrlD(m) // apply the block
	m = commit(m)
	got := string(m.Committed())
	if !strings.Contains(got, `"y": 2`) || !strings.Contains(got, `"z": 3`) {
		t.Errorf("object block edit not committed, got %q", got)
	}
}

func TestStructuralEnterArrayDrillsIntoEntries(t *testing.T) {
	m := New([]byte(`{"l":["a","b"]}`), func([]byte) error { return nil })
	m = down(m)  // key[0] -> block[0] (the array)
	m = enter(m) // arrays drill into their entries, not a raw block edit
	if m.state == stBlockEdit {
		t.Fatal("entering an array should not open a raw block edit")
	}
	u := m.selected()
	if u.typ != uScalar || !pathEq(u.path, []int{0, 0}) {
		t.Errorf("expected the first array entry selected, got %+v", u)
	}
}

// Opening an empty array must not change the document: a placeholder
// entry added just by navigating would be saved as [null].
func TestStructuralEnterEmptyArrayDoesNotAddEntry(t *testing.T) {
	m := New([]byte(`{"l":[]}`), func([]byte) error { return nil })
	m = down(m)  // key[0] -> block[0] (empty array)
	m = enter(m) // open the empty array
	if got := string(m.Value()); strings.Contains(got, "null") {
		t.Fatalf("opening an empty array added an entry: %q", got)
	}
	m = press(m, tea.KeyEsc) // back out without typing anything
	m = commit(m)
	if got := string(m.Committed()); strings.Contains(got, "null") || !strings.Contains(got, `"l": []`) {
		t.Errorf("empty array should stay empty, got %q", got)
	}
}

// Entering an empty array opens it as a block so the user can type entries.
func TestStructuralEnterEmptyArrayEditsAsBlock(t *testing.T) {
	m := New([]byte(`{"l":[]}`), func([]byte) error { return nil })
	m = down(m)
	m = enter(m)
	if m.state != stBlockEdit {
		t.Fatalf("expected a block edit of the empty array, state=%v", m.state)
	}
	m.textarea.SetValue(`["a"]`)
	m = ctrlD(m) // apply the block
	m = commit(m)
	if got := string(m.Committed()); !strings.Contains(got, `"a"`) {
		t.Errorf("typed entry not committed, got %q", got)
	}
}

// ApplyPending folds an open inline edit into the document, so an embedding
// form that saves while the user is still typing keeps the edit.
func TestApplyPendingCommitsInlineEdit(t *testing.T) {
	m := New([]byte(`{"port":80}`), func([]byte) error { return nil })
	m = down(m)
	m = enter(m)
	m.input.SetValue(`443`)
	m, err := m.ApplyPending()
	if err != nil {
		t.Fatalf("ApplyPending: %v", err)
	}
	if m.Editing() {
		t.Error("the inline edit should be closed after ApplyPending")
	}
	if got := string(m.Value()); !strings.Contains(got, `"port": 443`) {
		t.Errorf("pending edit not applied, got %q", got)
	}
}

func TestApplyPendingCommitsBlockEdit(t *testing.T) {
	m := New([]byte(`{"o":{"a":1}}`), func([]byte) error { return nil })
	m = down(m)
	m = enter(m) // object block edit
	m.textarea.SetValue(`{"a":2}`)
	m, err := m.ApplyPending()
	if err != nil {
		t.Fatalf("ApplyPending: %v", err)
	}
	if got := string(m.Value()); !strings.Contains(got, `"a": 2`) {
		t.Errorf("pending block edit not applied, got %q", got)
	}
}

func TestApplyPendingRejectsInvalidEdit(t *testing.T) {
	m := New([]byte(`{"port":80}`), func([]byte) error { return nil })
	m = down(m)
	m = enter(m)
	m.input.SetValue(`not json`)
	m, err := m.ApplyPending()
	if err == nil {
		t.Fatal("expected an error for an invalid pending edit")
	}
	if !m.Editing() {
		t.Error("an invalid pending edit should stay open")
	}
	if got := string(m.Value()); !strings.Contains(got, `"port": 80`) {
		t.Errorf("document changed by an invalid edit: %q", got)
	}
}

func TestRawModeToggleRoundTrips(t *testing.T) {
	m := New([]byte(`{"a":1}`), func([]byte) error { return nil })
	m = tab(m) // structural -> raw
	if m.mode != modeRaw {
		t.Fatalf("Tab should switch to raw mode, mode=%v", m.mode)
	}
	m.textarea.SetValue(`{"a":2}`)
	m = tab(m) // raw -> structural (reparses)
	if m.mode != modeStructural {
		t.Fatalf("Tab should switch back to structural, mode=%v", m.mode)
	}
	m = commit(m)
	if got := string(m.Committed()); !strings.Contains(got, `"a": 2`) {
		t.Errorf("raw edit not carried back into the tree, got %q", got)
	}
}

func TestValueReflectsLiveEditsWithoutCommit(t *testing.T) {
	m := New([]byte(`{"a":1}`), func([]byte) error { return nil })
	if got := string(m.Value()); got != "{\n  \"a\": 1\n}" {
		t.Errorf("initial Value = %q", got)
	}
	m = down(m)  // key[0] -> scalar[0]
	m = enter(m) // inline edit
	m.input.SetValue("2")
	m = enter(m) // apply (no commit)
	if m.Finished() {
		t.Fatal("editing a value must not finish the editor")
	}
	if got := string(m.Value()); !strings.Contains(got, `"a": 2`) {
		t.Errorf("Value after edit = %q, want it to reflect the change", got)
	}
}

func TestStructuralSaveIsImmediate(t *testing.T) {
	m := New([]byte(`{"a":1}`), func([]byte) error { return nil })
	m = ctrlD(m) // structural: commits without a preview step
	if !m.Finished() {
		t.Fatal("structural Ctrl-D should commit immediately")
	}
	if !strings.Contains(string(m.Committed()), `"a": 1`) {
		t.Errorf("unexpected committed content %q", m.Committed())
	}
}

func TestRawModeSaveStillPreviews(t *testing.T) {
	m := New([]byte(`{"a":1}`), func([]byte) error { return nil })
	m = tab(m)   // structural -> raw
	m = ctrlD(m) // raw save shows a preview to confirm
	if m.Finished() {
		t.Fatal("raw-mode save should preview before committing")
	}
	if m.state != stPreview {
		t.Fatalf("expected preview state, got %v", m.state)
	}
	m = enter(m) // confirm the preview
	if !m.Finished() {
		t.Fatal("Enter should confirm the raw-mode preview")
	}
}

func TestRawModeInvalidJSONBlocksToggle(t *testing.T) {
	m := New([]byte(`{"a":1}`), func([]byte) error { return nil })
	m = tab(m)
	m.textarea.SetValue(`{"a":`)
	m = tab(m) // should refuse to leave raw mode
	if m.mode != modeRaw {
		t.Errorf("invalid raw JSON should keep raw mode, mode=%v", m.mode)
	}
	if m.errMsg == "" {
		t.Error("expected a parse error when toggling with invalid JSON")
	}
}

func TestMalformedSeedOpensRawMode(t *testing.T) {
	m := New([]byte(`{not valid`), func([]byte) error { return nil })
	if m.mode != modeRaw {
		t.Errorf("malformed seed should open raw mode, mode=%v", m.mode)
	}
	if m.errMsg == "" {
		t.Error("expected a parse error message for malformed seed")
	}
}

func TestStructuralViewWindowsToSelection(t *testing.T) {
	// A tall document must scroll so the selected line stays on screen.
	// (Reverse-video highlight isn't asserted here: lipgloss strips
	// styling when stdout is not a TTY, as under `go test`. Highlight
	// placement is covered by render_test.go.)
	var b strings.Builder
	b.WriteString("{")
	for i := range 50 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `"key%02d":%d`, i, i)
	}
	b.WriteString("}")

	m := New([]byte(b.String()), func([]byte) error { return nil })
	m.SetSize(80, 12) // viewHeight == 8 lines

	for range 80 { // walk down to key40's key unit
		m = down(m)
	}
	view := m.View()
	if !strings.Contains(view, `"key40"`) {
		t.Errorf("selected key scrolled out of view:\n%s", view)
	}
	if strings.Contains(view, `"key00"`) {
		t.Errorf("far-off first key should have scrolled away:\n%s", view)
	}
}

func paste(m Model, s string) Model { m, _ = m.Update(tea.PasteMsg{Content: s}); return m }

// Pasted text reaches the inline, block and raw inputs.
func TestPasteReachesActiveInput(t *testing.T) {
	ok := func([]byte) error { return nil }

	m := New([]byte(`{"port":80}`), ok)
	m = enter(down(m))
	m = commit(enter(paste(m, "80")))
	if got := string(m.Committed()); !strings.Contains(got, `"port": 8080`) {
		t.Errorf("inline paste committed %q", got)
	}

	m = New([]byte(`{"a":{}}`), ok)
	m = enter(down(m))
	m.textarea.SetValue("")
	m = ctrlD(paste(m, "{\n  \"b\": 1\n}"))
	if got := string(m.Value()); m.state != stNavigating || !strings.Contains(got, `"b": 1`) {
		t.Errorf("block paste gave %q, err=%q", got, m.errMsg)
	}

	m = tab(m)
	m.textarea.SetValue("")
	m = paste(m, `{"c":2}`)
	if got := string(m.Value()); !strings.Contains(got, `"c": 2`) {
		t.Errorf("raw paste gave %q", got)
	}
}

// Without an open input a paste is not a command, and on the save preview it
// must not change the text the user is confirming.
func TestPasteIgnoredWithoutInput(t *testing.T) {
	m := New([]byte(`{"port":80}`), func([]byte) error { return nil })
	before := string(m.Value())
	m = paste(m, "d")
	if got := string(m.Value()); got != before {
		t.Errorf("paste while navigating changed the document to %q", got)
	}

	m = ctrlD(tab(m))
	if m.state != stPreview {
		t.Fatalf("precondition: state = %v, want the preview", m.state)
	}
	m = esc(paste(m, "junk"))
	if got := m.textarea.Value(); strings.Contains(got, "junk") {
		t.Errorf("paste on the preview changed the text to %q", got)
	}
}
