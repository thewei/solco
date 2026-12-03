package nativeui

import "testing"

func TestViewportClassOf(t *testing.T) {
	cases := []struct {
		w    float32
		want viewportClass
	}{
		{0, viewportRegular}, // first frame: nothing flashes
		{400, viewportCompact},
		{windowCompactBelow - 1, viewportCompact},
		{windowCompactBelow, viewportRegular},
		{windowWideFrom - 1, viewportRegular},
		{windowWideFrom, viewportWide},
	}
	for _, tc := range cases {
		if got := windowClass(tc.w); got != tc.want {
			t.Errorf("windowClass(%v) = %v, want %v", tc.w, got, tc.want)
		}
	}
	if got := surfaceClass(surfaceCompactBelow - 1); got != viewportCompact {
		t.Errorf("surfaceClass below the floor = %v, want Compact", got)
	}
}

func TestAutoFoldFoldsAndRestoresOnlyWhatItFolded(t *testing.T) {
	var f autoFold
	collapsed := false
	step := func(w float32) { f.step(w, windowCompactBelow, windowRestoreAbove, &collapsed) }

	step(0) // first frame: untouched
	step(1280)
	if collapsed {
		t.Fatal("a wide window must not fold")
	}
	step(800)
	if !collapsed {
		t.Fatal("narrowing past the floor must fold")
	}
	step(920) // inside the hysteresis band
	if !collapsed {
		t.Fatal("the band between fold and restore must not flip it back")
	}
	step(1000)
	if collapsed {
		t.Fatal("widening past the restore width must give the panel back")
	}

	// The user opens the panel while narrow: widening must not touch it, and
	// narrowing again must fold it again.
	step(700)
	collapsed = false
	f.userToggled()
	step(1100)
	if collapsed {
		t.Fatal("a panel the user opened stays open")
	}
	step(600)
	if !collapsed {
		t.Fatal("the next narrowing folds again")
	}

	// The user closed it while wide: it stays closed through a fold cycle.
	collapsed = true
	f = autoFold{}
	step(1280)
	step(700)
	step(1280)
	if !collapsed {
		t.Fatal("a panel the user closed must not be reopened by the window")
	}
}

func TestFitChipsDegradesTheWidestFirst(t *testing.T) {
	model := chipWidths{Full: 120, Short: 70, Icon: 30}
	effort := chipWidths{Full: 60, Short: 60, Icon: 24} // no short form
	const gap = 4

	got := fitChips(400, gap, []chipWidths{model, effort})
	if got[0] != chipFull || got[1] != chipFull {
		t.Fatalf("plenty of room: %v, want both Full", got)
	}
	// 184 wanted; 150 available: the wide model gives first (Full -> Short).
	got = fitChips(150, gap, []chipWidths{model, effort})
	if got[0] != chipShort || got[1] != chipFull {
		t.Fatalf("150: %v, want model Short, effort Full", got)
	}
	// 70+4+60 = 134 > 100: model goes to Icon (30+4+60 = 94 fits).
	got = fitChips(100, gap, []chipWidths{model, effort})
	if got[0] != chipIcon || got[1] != chipFull {
		t.Fatalf("100: %v, want model Icon, effort Full", got)
	}
	// Nothing fits: both end as icons rather than looping.
	got = fitChips(10, gap, []chipWidths{model, effort})
	if got[0] != chipIcon || got[1] != chipIcon {
		t.Fatalf("10: %v, want both Icon", got)
	}
}

func TestFitChipsSkipsLevelsThatSaveNothing(t *testing.T) {
	// A chip whose Short equals Full jumps straight to Icon.
	chip := chipWidths{Full: 60, Short: 60, Icon: 24}
	got := fitChips(30, 4, []chipWidths{chip})
	if got[0] != chipIcon {
		t.Fatalf("got %v, want Icon", got)
	}
}

func TestChipLabelsShortenWithoutLosingTheName(t *testing.T) {
	if got := shortenModelName("claude-sonnet-4-5-latest", 12); got != "sonnet-4-5" {
		t.Errorf("vendor prefix and channel suffix: got %q", got)
	}
	if got := shortenModelName("gpt-5.5-codex-extra-long", 12); got != "gpt-5.5-code…" && got != "gpt-5.5-cod…" {
		t.Errorf("long names are ellipsized to 12 runes, got %q", got)
	}
	if got := shortenModelName("gpt-5", 12); got != "gpt-5" {
		t.Errorf("short names stay whole, got %q", got)
	}
	for in, want := range map[string]string{"Medium": "Med", "Minimal": "Min", "High": "High", "Extra High": "XHigh"} {
		if got := effortShortLabel(in); got != want {
			t.Errorf("effortShortLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEffortToneRisesWithTheLevel(t *testing.T) {
	st := chatStyleFor(false)
	tones := []struct {
		label string
		want  string
	}{{"Low", "ink3"}, {"Medium", "link"}, {"High", "accent"}, {"XHigh", "warn"}}
	got := map[string]uint32{}
	for _, tc := range tones {
		c := effortTone(st, tc.label)
		got[tc.want] = uint32(c.R)<<24 | uint32(c.G)<<16 | uint32(c.B)<<8 | uint32(c.A)
	}
	if len(got) < 4 {
		t.Fatalf("four effort levels must map to four distinct tones, got %v", got)
	}
}

func TestComposerChipLevelsHonourAbsentChips(t *testing.T) {
	model := chipWidths{Full: 100, Short: 60, Icon: 30}
	effort := chipWidths{Full: 60, Short: 40, Icon: 30}
	m, e := composerChipLevels(500, model, effort, true, true)
	if m != chipFull || e != chipFull {
		t.Fatalf("roomy: %v %v", m, e)
	}
	m, e = composerChipLevels(70, model, effort, true, true)
	if m == chipFull || e == chipFull {
		t.Fatalf("70 cannot hold 164 of chips: %v %v", m, e)
	}
	m, _ = composerChipLevels(40, model, chipWidths{}, true, false)
	if m != chipIcon {
		t.Fatalf("a lone model chip in 40 must be an icon, got %v", m)
	}
	if room := composerChipRoom(100, 60, 60); room != 0 {
		t.Fatalf("room never goes negative, got %v", room)
	}
}
