package settings

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestMemoryStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore(Default())
	got, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got.General.Appearance = "dark"
	if err := store.Save(ctx, got); err != nil {
		t.Fatal(err)
	}
	reloaded, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.General.Appearance != "dark" {
		t.Fatalf("appearance = %q", reloaded.General.Appearance)
	}
}

func TestFileStoreMissingUsesDefaults(t *testing.T) {
	store := NewFileStore(t.TempDir())
	got, err := store.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.SchemaVersion != CurrentSchemaVersion || got.Terminal.FontSize != 13 {
		t.Fatalf("unexpected defaults: %#v", got)
	}
}

func TestFileStoreRoundTripAtomically(t *testing.T) {
	dir := t.TempDir()
	store := NewFileStore(dir)
	value := Default()
	value.Terminal.FontSize = 15
	value.General.RestoreWindow = false

	if err := store.Save(context.Background(), value); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Terminal.FontSize != 15 || got.General.RestoreWindow {
		t.Fatalf("roundtrip mismatch: %#v", got)
	}
	info, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("settings mode = %o", info.Mode().Perm())
	}
	matches, err := filepath.Glob(filepath.Join(dir, ".settings-*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("temp files left behind: %v", matches)
	}
}

// TestFileStoreIgnoresTheRetiredHiddenSessionsList pins the migration off
// the old "hide" list: a settings file that still carries it loads fine, the
// list is dropped, and the next save no longer writes it — the sessions it
// named are simply no longer hidden.
func TestFileStoreIgnoresTheRetiredHiddenSessionsList(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"schema_version":` + strconv.Itoa(CurrentSchemaVersion) + `,"session":{"route":"/history","hidden_sessions":["codex:a","pi:b"]}}`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewFileStore(dir)
	got, err := store.Load(context.Background())
	if err != nil {
		t.Fatalf("a legacy file with hidden_sessions must still load: %v", err)
	}
	if got.Session.Route != "/history" {
		t.Fatalf("the rest of the legacy file was lost: %#v", got.Session)
	}
	if err := store.Save(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "hidden_sessions") {
		t.Fatalf("the retired list was written back: %s", data)
	}
}

// TestFileStoreIgnoresTheRetiredFilesPreviewSwitch pins the retirement of
// the "Rich file preview" switch (2026-11-08, Files preview native first): a
// settings file that still carries general.webview_files_preview loads fine,
// the key is dropped, and the next save no longer writes it.
func TestFileStoreIgnoresTheRetiredFilesPreviewSwitch(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"schema_version":` + strconv.Itoa(CurrentSchemaVersion) + `,"general":{"appearance":"dark","webview_files_preview":false}}`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewFileStore(dir)
	got, err := store.Load(context.Background())
	if err != nil {
		t.Fatalf("a legacy file with webview_files_preview must still load: %v", err)
	}
	if got.General.Appearance != "dark" {
		t.Fatalf("the rest of the legacy file was lost: %#v", got.General)
	}
	if err := store.Save(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "webview_files_preview") {
		t.Fatalf("the retired key was written back: %s", data)
	}
}

func TestTabsInTitleBarByDefault(t *testing.T) {
	var g GeneralSettings
	if !g.TabsInTitleBar() {
		t.Fatal("an absent tabs_placement must mean the title-bar Tab bar")
	}
	g.TabsPlacement = "sidebar"
	if g.TabsInTitleBar() {
		t.Fatal(`"sidebar" must keep the Tabs in the sidebar tree`)
	}
}

// The isolated Stage is on unless the person turned it off (2026-11-16): a settings file written before the switch existed
// has no `isolated_stage` at all, and the default has to be on — a window squeezed onto a real screen is clamped by the
// app's minimum width, which is what makes its text small.
func TestTheIsolatedStageIsOnByDefault(t *testing.T) {
	var fresh RemoteDesktopSettings
	if !fresh.StageIsolated() {
		t.Fatal("a settings file without the switch must mean on")
	}
	off := false
	explicit := RemoteDesktopSettings{IsolatedStage: &off}
	if explicit.StageIsolated() {
		t.Fatal("a person who turned it off must stay off")
	}
	on := true
	if !(RemoteDesktopSettings{IsolatedStage: &on}).StageIsolated() {
		t.Fatal("an explicit on must be on")
	}
}

// A window of an app on the phone starts at the size that app was last left at, or at the default for an app never
// touched (2026-11-19, the way Snug's zoom book works): the memory is per app, bounded to the range the phone can undo,
// and an app the person set back to its own size stays at 0 instead of falling back to the default.
func TestTextStepsAreRememberedPerAppAndFallBackToTheDefault(t *testing.T) {
	var r RemoteDesktopSettings
	if got := r.TextStepsFor("com.apple.Terminal"); got != DefaultTextSteps {
		t.Fatalf("an app never touched = the default %d, got %d", DefaultTextSteps, got)
	}
	if got := r.TextStepsFor(""); got != 0 {
		t.Fatalf("no bundle id = nothing to zoom, got %d", got)
	}
	r.RememberTextSteps("com.apple.Terminal", 5)
	r.RememberTextSteps("dev.zed.Zed", 0)
	if got := r.TextStepsFor("com.apple.Terminal"); got != 5 {
		t.Fatalf("remembered 5, got %d", got)
	}
	if got := r.TextStepsFor("dev.zed.Zed"); got != 0 {
		t.Fatalf("an app put back to its own size stays at 0, got %d", got)
	}
	if got := r.TextStepsFor("com.googlecode.iterm2"); got != DefaultTextSteps {
		t.Fatalf("another app is untouched by that memory, got %d", got)
	}
	r.RememberTextSteps("com.apple.Terminal", 99)
	r.RememberTextSteps("dev.zed.Zed", -3)
	if got := r.TextStepsFor("com.apple.Terminal"); got != MaxTextSteps {
		t.Fatalf("steps are capped at %d, got %d", MaxTextSteps, got)
	}
	if got := r.TextStepsFor("dev.zed.Zed"); got != 0 {
		t.Fatalf("the phone never shrinks below the app's own size, got %d", got)
	}
}
