package herdr

import (
	"context"
	"hash/fnv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// History and find for a herdr-core terminal (2026-11-14 decision, P2b-3).
// The core's one text read is `terminal.read`: the screen plus `lines` of
// history, as text. Both the phone's History view and the desktop find bar
// are built on it; Solco keeps no scrollback copy, each call asks again.

// coreHistoryLines is how many history lines above the screen one read asks
// for. The phone Host caps what it sends on top of this.
const coreHistoryLines = 50000

// coreReadHistory is the whole retained text of a terminal: history and screen.
func (m *Manager) coreReadHistory(ctx context.Context, session, address string) (string, error) {
	name, _ := coreSessionOf(session)
	var result struct {
		Text string `json:"text"`
	}
	params := map[string]any{"terminal": address, "lines": coreHistoryLines}
	timeout := 15 * time.Second
	if dl, ok := ctx.Deadline(); ok {
		timeout = time.Until(dl)
	}
	if err := coreCallFor(CoreSocketPath(name), "terminal.read", params, &result, timeout); err != nil {
		return "", err
	}
	return result.Text, nil
}

// coreRetainedText answers ReadPaneRetainedText. The revision is a hash of
// the text: the core has no content counter, and the phone only compares it.
func (m *Manager) coreRetainedText(ctx context.Context, session, address string) (*PaneRetainedText, error) {
	text, err := m.coreReadHistory(ctx, session, address)
	if err != nil {
		return nil, err
	}
	text = strings.TrimRight(text, "\n")
	rows := uint64(0)
	if text != "" {
		rows = uint64(strings.Count(text, "\n") + 1)
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(text))
	return &PaneRetainedText{Text: text, RetainedRows: rows, ContentRevision: h.Sum64()}, nil
}

// coreFindStore remembers, per terminal and query, which match the bar is on:
// the Herdr form keeps that server-side, the core has no such state, and the
// bar only shows "n of m" and steps with the arrows.
type coreFindStore struct {
	mu  sync.Mutex
	pos map[string]int
}

func (s *coreFindStore) step(key string, total int, direction string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pos == nil {
		s.pos = make(map[string]int)
	}
	cur, seen := s.pos[key]
	switch {
	case !seen:
		cur = 0
		if direction == "backward" {
			cur = total - 1
		}
	case direction == "backward":
		cur = (cur - 1 + total) % total
	default:
		cur = (cur + 1) % total
	}
	s.pos[key] = cur
	return cur
}

func (s *coreFindStore) forget(key string) {
	s.mu.Lock()
	delete(s.pos, key)
	s.mu.Unlock()
}

// coreFindMatches lists the matches of query in text. Smart case: a query
// with an upper-case letter matches exactly, otherwise case is ignored.
func coreFindMatches(text, query string) []PaneTextRange {
	exact := strings.IndexFunc(query, unicode.IsUpper) >= 0
	needle := []rune(query)
	if !exact {
		needle = []rune(strings.ToLower(query))
	}
	var out []PaneTextRange
	for row, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		hay := []rune(line)
		if !exact {
			hay = []rune(strings.ToLower(line))
		}
		if len(hay) != len([]rune(line)) { // lower-casing changed the width: skip the row
			continue
		}
		for col := 0; col+len(needle) <= len(hay); {
			if string(hay[col:col+len(needle)]) != string(needle) {
				col++
				continue
			}
			out = append(out, PaneTextRange{
				Start: PaneTextPoint{Row: uint32(row), Col: uint32(col)},
				End:   PaneTextPoint{Row: uint32(row), Col: uint32(col + len(needle) - 1)},
			})
			col += len(needle)
		}
	}
	return out
}

// coreCopySearch answers CopySearch for a core terminal.
func (m *Manager) coreCopySearch(ctx context.Context, session string, params PaneCopySearchParams) (*PaneCopySearchResult, error) {
	text, err := m.coreReadHistory(ctx, session, params.PaneID)
	if err != nil {
		return nil, err
	}
	matches := coreFindMatches(text, params.Query)
	h := fnv.New64a()
	_, _ = h.Write([]byte(text))
	result := &PaneCopySearchResult{
		Type: "pane_copy_search", PaneID: params.PaneID, ContentRevision: h.Sum64(),
		Matches: matches, Total: uint64(len(matches)),
	}
	key := session + "\x00" + params.PaneID + "\x00" + params.Query
	if len(matches) == 0 {
		m.coreFinds.forget(key)
		return result, nil
	}
	idx := m.coreFinds.step(key, len(matches), params.Direction)
	cur := uint32(idx)
	global := uint64(idx)
	result.Current, result.CurrentGlobal = &cur, &global
	return result, nil
}
