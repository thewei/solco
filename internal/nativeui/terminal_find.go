package nativeui

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/thewei/solco/internal/herdr"
)

// terminalFindState drives the native Terminal find bar. Under herdr-core
// (which carries local scrollback via `hc attach --history`), it uses MyGo /
// libghostty-vt's native highlighted search (`term.Search` / `OnSearch`);
// under Herdr TUI it uses the live Herdr `pane.copy_search` adapter.
type terminalFindState struct {
	open        bool
	sidePanel   bool
	query       string
	paneID      string
	terminalID  string
	native      bool
	nativeQuery string
	// step cursor & revision cached for forward/backward stepping
	revision  uint64
	lastMatch *herdr.PaneTextRange
	cursor    herdr.PaneTextPoint
	// result presentation
	total    int
	current  int
	busy     bool
	searched bool
	errText  string
	gen      atomic.Uint64
}

func (s *Shell) terminalSurfaceByID(terminalID string) *terminalSurface {
	if terminalID == "" {
		return nil
	}
	if surface := s.terminals[terminalID]; surface != nil {
		return surface
	}
	return s.sidePanelTerminals[terminalID]
}

func (s *Shell) endNativeTerminalFind() {
	if s.terminalFind.terminalID == "" {
		return
	}
	if surface := s.terminalSurfaceByID(s.terminalFind.terminalID); surface != nil && surface.term != nil {
		surface.term.EndSearch()
	}
	s.terminalFind.native = false
	s.terminalFind.nativeQuery = ""
}

func (s *Shell) applyNativeTerminalSearchStatus(terminalID string, st terminal.SearchStatus) {
	if !s.terminalFind.open || !s.terminalFind.native || s.terminalFind.terminalID != terminalID {
		return
	}
	s.terminalFind.busy = st.Searching
	s.terminalFind.searched = st.Text != ""
	s.terminalFind.total = st.Total
	if st.Selected > 0 {
		s.terminalFind.current = st.Selected - 1
	} else {
		s.terminalFind.current = 0
	}
	s.terminalFind.errText = ""
}

func (s *Shell) closeTerminalFind() {
	s.endNativeTerminalFind()
	s.terminalFind.open = false
	s.terminalFind.sidePanel = false
	s.terminalFind.errText = ""
	s.terminalFind.revision = 0
	s.terminalFind.lastMatch = nil
	s.terminalFind.cursor = herdr.PaneTextPoint{}
}

func (s *Shell) rebindTerminalFind(paneID, terminalID string) {
	if !s.terminalFind.open || s.terminalFind.sidePanel || s.terminalFind.paneID == paneID {
		return
	}
	s.endNativeTerminalFind()
	s.terminalFind.paneID = paneID
	s.terminalFind.terminalID = terminalID
	s.terminalFind.revision = 0
	s.terminalFind.lastMatch = nil
	s.terminalFind.cursor = herdr.PaneTextPoint{}
	s.terminalFind.total = 0
	s.terminalFind.current = 0
	s.terminalFind.searched = false
	s.terminalFind.errText = ""
	if strings.TrimSpace(s.terminalFind.query) != "" {
		s.runTerminalFind("forward")
	}
}

// terminalFindBar renders the floating find bar for the center Terminal.
// Hidden surfaces never receive it (surface focus ownership, plan §34).
func (s *Shell) terminalFindBar(c *ui.Context) {
	if !s.terminalFind.open || s.terminalFind.sidePanel || s.surface.current() != WorkspaceSurfaceTerminal {
		return
	}
	s.renderTerminalFindBar(c)
}

// sidePanelTerminalFindBar renders the find bar inside the right-panel
// Terminal page when ⌘F was invoked from the right panel.
func (s *Shell) sidePanelTerminalFindBar(c *ui.Context) {
	if !s.terminalFind.open || !s.terminalFind.sidePanel {
		return
	}
	s.renderTerminalFindBar(c)
}

func (s *Shell) renderTerminalFindBar(c *ui.Context) {
	t := c.Theme()
	sp := Spacing()

	ui.Row(c).FillWidth().Padding(sp.XS, sp.M).Gap(sp.S).AlignItems(ui.Center).
		Background(designTokens(t.Dark).Panel).BorderWidth(0, 0, 1, 0).
		BorderColor(designTokens(t.Dark).BorderSubtle).Children(func() {
		field := searchField(c, &s.terminalFind.query).Grow(1).Label("Terminal find query").AutoFocus()
		if field.Changed() {
			s.terminalFind.revision = 0
			s.terminalFind.lastMatch = nil
			s.terminalFind.cursor = herdr.PaneTextPoint{}
			if strings.TrimSpace(s.terminalFind.query) == "" {
				s.endNativeTerminalFind()
				s.terminalFind.gen.Add(1)
				s.terminalFind.busy = false
				s.terminalFind.searched = false
				s.terminalFind.total = 0
				s.terminalFind.current = 0
				s.terminalFind.errText = ""
			} else {
				s.runTerminalFind("forward")
			}
		}
		if strings.TrimSpace(s.terminalFind.query) != "" {
			if c.Shortcut(ui.Shift, ui.KeyEnter) {
				s.runTerminalFind("backward")
			} else if c.Shortcut(0, ui.KeyEnter) {
				s.runTerminalFind("forward")
			}
		}
		count := terminalFindCountLabel(&s.terminalFind)
		ui.Text(c, count).FontSize(Typography().Micro).TextColor(t.TextMuted).SingleLine()
		if s.terminalFind.busy {
			ui.Spinner(c).Size(12, 12)
		}
		if iconAction(c, iconArrowUp, "Previous match").Clicked() {
			s.runTerminalFind("backward")
		}
		if iconAction(c, iconArrowDown, "Next match").Clicked() {
			s.runTerminalFind("forward")
		}
		if iconAction(c, iconClose, "Close find").Clicked() {
			s.closeTerminalFind()
		}
	})
	if s.terminalFind.errText != "" {
		ui.Text(c, s.terminalFind.errText).FontSize(Typography().Micro).TextColor(t.Danger)
	}
}

// terminalFindCountLabel keeps the match counter honest: an empty query has
// not searched anything yet, and a non-empty query that has not completed a
// search shows no claim either (2026-10-06 round five: "no matches" used to
// render before the first keystroke).
func terminalFindCountLabel(state *terminalFindState) string {
	if strings.TrimSpace(state.query) == "" || !state.searched {
		return ""
	}
	if state.total > 0 {
		return itoa(state.current+1) + " of " + itoa(state.total)
	}
	return "no matches"
}

// runTerminalFind executes one CopySearch transaction against the bound
// pane. Errors surface in the bar; no client-side VT shadow index exists.
// A pane that is still streaming rejects the copy with "pane content
// changed"; the search retries once after a short settle delay before it
// reports failure (2026-10-06 F21: live panes were unsearchable).
func (s *Shell) runTerminalFind(direction string) {
	if s.terminalFind.paneID == "" || strings.TrimSpace(s.terminalFind.query) == "" {
		return
	}
	// Under herdr-core (`hc attach --history`), use libghostty-vt's native
	// highlighted search directly on the attached terminal surface.
	if herdr.ParseRef(s.activeInstance).Core {
		if surface := s.terminalSurfaceByID(s.terminalFind.terminalID); surface != nil && surface.term != nil {
			q := s.terminalFind.query
			s.terminalFind.native = true
			s.terminalFind.errText = ""
			if s.terminalFind.nativeQuery != q {
				s.terminalFind.nativeQuery = q
				surface.term.Search(q)
			} else if direction == "backward" {
				surface.term.SearchPrevious()
			} else {
				surface.term.SearchNext()
			}
			s.applyNativeTerminalSearchStatus(s.terminalFind.terminalID, surface.term.SearchStatus())
			return
		}
	}
	s.terminalFind.native = false
	s.terminalFind.busy = true
	gen := s.terminalFind.gen.Add(1)

	session := s.activeInstance
	paneID := s.terminalFind.paneID
	query := s.terminalFind.query
	revision := s.terminalFind.revision
	cursor := s.terminalFind.cursor
	var prev *herdr.PaneTextRange
	if s.terminalFind.lastMatch != nil {
		cp := *s.terminalFind.lastMatch
		prev = &cp
	}
	go func() {
		result, err := s.copySearchOnce(session, paneID, query, direction, revision, cursor, prev)
		if err != nil && isPaneContentChanged(err) {
			time.Sleep(700 * time.Millisecond)
			result, err = s.copySearchOnce(session, paneID, query, direction, 0, herdr.PaneTextPoint{}, nil)
		}
		s.applyGuarded(s.terminalFind.gen.Load, gen, func() {
			s.terminalFind.busy = false
			s.terminalFind.searched = true
			if err != nil {
				if isPaneContentChanged(err) {
					slog.Debug("terminal find gave up on streaming pane", "pane", paneID, "err", err)
					s.terminalFind.errText = "The pane is still outputting — wait a moment, then search again."
				} else {
					s.terminalFind.errText = "Search unavailable: " + err.Error()
				}
				return
			}
			s.terminalFind.errText = ""
			if result == nil {
				s.terminalFind.total = 0
				s.terminalFind.current = 0
				s.terminalFind.revision = 0
				s.terminalFind.lastMatch = nil
				return
			}
			s.terminalFind.revision = result.ContentRevision
			s.terminalFind.total = int(result.Total)
			if result.Current != nil {
				s.terminalFind.current = int(*result.Current)
			} else {
				s.terminalFind.current = 0
			}
			if len(result.Matches) > 0 {
				idx := s.terminalFind.current
				if idx < 0 || idx >= len(result.Matches) {
					idx = 0
				}
				m := result.Matches[idx]
				s.terminalFind.lastMatch = &m
				s.terminalFind.cursor = m.Start
				if surface := s.terminals[s.terminalFind.terminalID]; surface != nil {
					if surface.scrollMax > 0 {
						// Scrollback rows increase downward from top; bring matched row into view.
						offset := int(surface.scrollMax) - int(m.Start.Row)
						if offset < 0 {
							offset = 0
						} else if offset > int(surface.scrollMax) {
							offset = int(surface.scrollMax)
						}
						if uint64(offset) != surface.scrollOffset {
							surface.scrollOffset = uint64(offset)
							s.dispatchPaneScroll(paneID, offset)
						}
					}
					// Highlight visible matches in libghostty-vt while CopySearch
					// remains authoritative for full-scrollback total/current counts.
					if surface.term != nil {
						surface.term.Search(query)
					}
				}
			} else {
				s.terminalFind.lastMatch = nil
				if surface := s.terminals[s.terminalFind.terminalID]; surface != nil && surface.term != nil {
					surface.term.EndSearch()
				}
			}
		})
	}()
}

// copySearchOnce performs one bounded CopySearch RPC.
func (s *Shell) copySearchOnce(session, paneID, query, direction string, revision uint64, cursor herdr.PaneTextPoint, previous *herdr.PaneTextRange) (*herdr.PaneCopySearchResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), TerminalSearchTimeout)
	defer cancel()
	return s.runtime.CopySearch(ctx, session, herdr.PaneCopySearchParams{
		PaneID:          paneID,
		Query:           query,
		Direction:       direction,
		Cursor:          cursor,
		ContentRevision: revision,
		Previous:        previous,
	})
}

// isPaneContentChanged reports whether the Herdr copy_search rejection was
// the benign live-pane race rather than a real failure.
func isPaneContentChanged(err error) bool {
	return err != nil && strings.Contains(err.Error(), "pane content changed")
}
