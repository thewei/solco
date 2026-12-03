package nativeui

import (
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// terminalPaneMenu is the right-click menu of one attached Herdr Pane. It
// provides native-terminal clipboard & screen actions (Copy Selection, Paste
// with full MIME/image support, Select All, Clear Terminal) above the shared
// pane overflow items so the terminal surface aligns with native Terminal /
// Ghostty while preserving pane controls.
func (s *Shell) terminalPaneMenu(c *ui.Context, m *ui.Menu, surface *terminalSurface) {
	selectedText, hasSelection := "", false
	altScreen := false
	if surface != nil && surface.term != nil {
		selectedText, hasSelection = surface.term.SelectionText()
		altScreen = surface.term.AltScreen()
	}
	if m.Item("Copy").Shortcut(ui.Cmd, ui.KeyC).Disabled(!hasSelection || selectedText == "").Chosen() {
		s.copyToClipboard(selectedText)
	}
	if m.Item("Paste").Shortcut(ui.Cmd, ui.KeyV).Chosen() && surface != nil && surface.term != nil {
		if svc := c.Services(); len(svc.ClipboardFormats()) > 0 {
			d := svc.ReadClipboardData()
			if len(d.Formats()) > 0 {
				surface.term.PasteData(d)
			} else if text := c.ReadClipboard(); text != "" {
				surface.term.PasteData(transfer.TextData(text))
			}
		} else if text := c.ReadClipboard(); text != "" {
			surface.term.Paste(text)
		}
	}
	if m.Item("Select All").Shortcut(ui.Cmd, ui.KeyA).Chosen() && surface != nil && surface.term != nil {
		surface.term.SelectAll()
	}
	if m.Item("Clear Terminal").Disabled(altScreen).Chosen() && surface != nil && surface.term != nil {
		surface.term.ClearScreen()
	}
	m.Separator()
	s.paneOverflowItems(m, surface.paneID, surface.label)
}
