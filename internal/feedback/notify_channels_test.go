package feedback

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/thewei/solco/internal/settings"
)

func TestAWebhookChannelRetiresTheOldWorkerFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "Feedback")
	_ = os.MkdirAll(dir, 0o700)
	if channelsConfigured(dir) {
		t.Fatal("a channel appeared out of nowhere")
	}
	cur := settings.Default()
	cur.Notifications.Channels = []settings.NotificationChannel{{ID: "a", Enabled: false}}
	if err := settings.NewFileStore(root).Save(context.Background(), cur); err != nil {
		t.Fatal(err)
	}
	if channelsConfigured(dir) {
		t.Fatal("a switched-off channel counted")
	}
	cur.Notifications.Channels[0].Enabled = true
	if err := settings.NewFileStore(root).Save(context.Background(), cur); err != nil {
		t.Fatal(err)
	}
	if !channelsConfigured(dir) {
		t.Fatal("an enabled channel did not replace the Worker file")
	}
}

func TestWorkerCardCarriesTheWebLinkOnlyWhenConfigured(t *testing.T) {
	got := make(chan map[string]string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]string
		_ = json.NewDecoder(r.Body).Decode(&m)
		got <- m
	}))
	defer srv.Close()
	n := Notice{Thread: ThreadSummary{ID: "t1", Title: "solco · Cursor", Project: "solco", Client: "Cursor"},
		Ask: Ask{ID: "a1", Questions: []Question{{ID: "q", Text: "Ship it?"}}}}
	cfg := WorkerConfig{URL: srv.URL, Token: "tok"}

	WorkerNotifier{Config: cfg}.Notify(context.Background(), n)
	if m := <-got; m["webUrl"] != "" || m["thread"] != "t1" {
		t.Fatalf("no address, no web link: %v", m)
	}
	WorkerNotifier{Config: cfg, WebBase: "https://fb.example.com"}.Notify(context.Background(), n)
	if m := <-got; m["webUrl"] != "https://fb.example.com/#ask=a1&thread=t1" {
		t.Fatalf("web link: %v", m)
	}
}
