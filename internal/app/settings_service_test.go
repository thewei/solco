package app

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/thewei/solco/internal/settings"
)

func TestSettingsServiceLoadFailureKeepsDefaults(t *testing.T) {
	dir := t.TempDir()
	// Write a corrupt settings file; startup must survive with defaults.
	store := settings.NewFileStore(dir)
	if err := os.WriteFile(filepath.Join(dir, settings.FileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	service := NewSettingsService(store)
	if service.LoadError() == nil {
		t.Fatal("expected a recorded load error for the corrupt file")
	}
	current := service.Current()
	if !reflect.DeepEqual(current, settings.Default()) {
		t.Fatalf("corrupt load = %+v, want defaults", current)
	}

	// A successful update over the corrupt start must still persist.
	updated, err := service.Update(context.Background(), func(v *settings.Settings) error {
		v.Terminal.FontSize = 14
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Terminal.FontSize != 14 {
		t.Fatalf("updated font size = %v", updated.Terminal.FontSize)
	}
}

func TestSettingsServiceUpdatePersistsAndRejectsInvalid(t *testing.T) {
	store := settings.NewMemoryStore(settings.Default())
	service := NewSettingsService(store)

	updated, err := service.Update(context.Background(), func(v *settings.Settings) error {
		v.General.Appearance = "dark"
		v.Terminal.Scrollback = 32 * 1024 * 1024
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.General.Appearance != "dark" || updated.Terminal.Scrollback != 32*1024*1024 {
		t.Fatalf("update = %+v", updated)
	}
	if !reflect.DeepEqual(service.Current(), updated) {
		t.Fatal("Current did not publish the updated snapshot")
	}
	if persisted, err := store.Load(context.Background()); err != nil || persisted.General.Appearance != "dark" {
		t.Fatalf("store did not persist the update: %+v %v", persisted, err)
	}

	if _, err := service.Update(context.Background(), func(v *settings.Settings) error {
		v.Terminal.FontSize = 99
		return nil
	}); err == nil {
		t.Fatal("expected validation failure for font size 99")
	}
	if service.Current().Terminal.FontSize == 99 {
		t.Fatal("failed update must not change the current snapshot")
	}
}

func TestSettingsServiceSurvivesRestartOverFileStore(t *testing.T) {
	dir := t.TempDir()

	first := NewSettingsService(settings.NewFileStore(dir))
	if _, err := first.Update(context.Background(), func(v *settings.Settings) error {
		v.General.Appearance = "light"
		v.General.RestoreWindow = false
		v.Terminal.FontFamily = "Menlo"
		v.Terminal.OptionAsAlt = false
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A brand-new service over the same user-data directory, as after relaunch.
	second := NewSettingsService(settings.NewFileStore(dir))
	if second.LoadError() != nil {
		t.Fatalf("relaunch load error: %v", second.LoadError())
	}
	got := second.Current()
	want := first.Current()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("relaunch settings = %+v, want %+v", got, want)
	}
	if got.General.Appearance != "light" || got.General.RestoreWindow || got.Terminal.FontFamily != "Menlo" || got.Terminal.OptionAsAlt {
		t.Fatalf("relaunched settings lost persisted values: %+v", got)
	}
}

func TestWindowStateKey(t *testing.T) {
	if got := WindowStateKey(true); got != "main" {
		t.Fatalf("WindowStateKey(true) = %q", got)
	}
	if got := WindowStateKey(false); got != "" {
		t.Fatalf("WindowStateKey(false) = %q", got)
	}
}

func TestValidateSettings(t *testing.T) {
	valid := settings.Default()
	if err := ValidateSettings(&valid); err != nil {
		t.Fatalf("defaults must validate: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*settings.Settings)
	}{
		{"unknown appearance", func(v *settings.Settings) { v.General.Appearance = "solarized" }},
		{"tiny font", func(v *settings.Settings) { v.Terminal.FontSize = 2 }},
		{"huge font", func(v *settings.Settings) { v.Terminal.FontSize = 64 }},
		{"line height below one", func(v *settings.Settings) { v.Terminal.LineHeight = 0.5 }},
		{"scrollback too small", func(v *settings.Settings) { v.Terminal.Scrollback = 1024 }},
		{"empty font family", func(v *settings.Settings) { v.Terminal.FontFamily = "  " }},
		{"opacity negative", func(v *settings.Settings) { v.General.Opacity = -0.1 }},
		{"opacity too high", func(v *settings.Settings) { v.General.Opacity = 1.1 }},
		{"opacity below minimum", func(v *settings.Settings) { v.General.Opacity = 0.3 }},
	}
	for _, tc := range cases {
		value := settings.Default()
		tc.mutate(&value)
		if err := ValidateSettings(&value); err == nil {
			t.Fatalf("%s: expected validation failure", tc.name)
		}
	}

	for _, validOpacity := range []float64{0, 0.5, 0.85, 1.0} {
		value := settings.Default()
		value.General.Opacity = validOpacity
		if err := ValidateSettings(&value); err != nil {
			t.Fatalf("valid opacity %v failed validation: %v", validOpacity, err)
		}
	}
}

func TestSettingsServiceDeepCopyRollbackAndConcurrency(t *testing.T) {
	init := settings.Default()
	init.Agents.Enabled = map[string]bool{"codex": false}
	init.RemoteDesktop.TextSteps = map[string]int{"com.apple.Terminal": 2}
	init.Notifications.Channels = []settings.NotificationChannel{{ID: "c1", Name: "Hook", Enabled: true}}
	flag := true
	init.RemoteDesktop.IsolatedStage = &flag

	service := NewSettingsService(settings.NewMemoryStore(init))

	// A failed validation must roll back mutations to maps, slices, and pointers.
	if _, err := service.Update(context.Background(), func(v *settings.Settings) error {
		v.Agents.Enabled["claude"] = false
		v.RemoteDesktop.TextSteps["com.apple.Terminal"] = 6
		v.Notifications.Channels[0].Enabled = false
		*v.RemoteDesktop.IsolatedStage = false
		v.Terminal.FontSize = 99 // invalid
		return nil
	}); err == nil {
		t.Fatal("expected validation failure")
	}

	cur := service.Current()
	if !cur.Agents.IsEnabled("claude") {
		t.Fatal("failed update leaked Agents.Enabled mutation")
	}
	if cur.RemoteDesktop.TextSteps["com.apple.Terminal"] != 2 {
		t.Fatalf("failed update leaked TextSteps mutation: %d", cur.RemoteDesktop.TextSteps["com.apple.Terminal"])
	}
	if !cur.Notifications.Channels[0].Enabled {
		t.Fatal("failed update leaked Notifications.Channels mutation")
	}
	if !cur.RemoteDesktop.StageIsolated() {
		t.Fatal("failed update leaked IsolatedStage pointer mutation")
	}

	// Concurrent reads of Current() snapshots while Update() mutates maps must not race.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			snap := service.Current()
			_ = snap.Agents.Enabled["codex"]
			_ = snap.RemoteDesktop.TextSteps["com.apple.Terminal"]
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_, _ = service.Update(context.Background(), func(v *settings.Settings) error {
				v.Agents.Enabled["codex"] = i%2 == 0
				v.RemoteDesktop.TextSteps["com.apple.Terminal"] = i % 8
				return nil
			})
		}
	}()
	wg.Wait()
}
