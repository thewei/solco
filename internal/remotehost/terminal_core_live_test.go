package remotehost

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/thewei/solco/internal/herdr"
)

// The whole seam against a real herdr-core (HC_TEST_BIN names a real hc, in a
// throwaway core under /tmp): the phone lists the core instance, is told the
// terminal's own grid, and sees the terminal's screen in terminal frames.
func TestPhoneObservesARealCoreTerminal(t *testing.T) {
	bin := os.Getenv("HC_TEST_BIN")
	if bin == "" {
		t.Skip("set HC_TEST_BIN to a real hc binary to run the herdr-core live tests")
	}
	home, err := os.MkdirTemp("/tmp", "hcr")
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"HC_SOCKET":       filepath.Join(home, "c.sock"),
		"XDG_STATE_HOME":  filepath.Join(home, "state"),
		"XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_RUNTIME_DIR": filepath.Join(home, "run"),
		"HC_BIN_PATH":     bin,
	} {
		t.Setenv(k, v)
	}
	t.Cleanup(func() {
		_ = exec.Command(bin, "server", "stop").Run()
		_ = os.RemoveAll(home)
	})
	if out, err := exec.Command(bin, "run", "--bg", "--name", "talk", "--", "sh", "-c", "echo PHONE-SEES-THIS; exec sleep 60").CombinedOutput(); err != nil {
		t.Fatalf("hc run: %v\n%s", err, out)
	}

	srv, err := New(Options{Config: Config{Mode: ModeLoopback, Port: 7788}, Dir: t.TempDir(), Backend: NewManagerBackend(herdr.NewManager()), HostName: "Test Mac", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := srv.Devices().Add("Test Phone")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { srv.Close(); ts.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/api/v3/terminals/t1/stream?instance=core%2Fdefault&cols=40&rows=12",
		&websocket.DialOptions{Subprotocols: []string{subprotocolBearer, token}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()

	sawPane, sawFull := false, false
	var screen strings.Builder
	for !strings.Contains(screen.String(), "PHONE-SEES-THIS") {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("stream ended: %v (screen %q)", err, screen.String())
		}
		switch {
		case typ == websocket.MessageText && strings.Contains(string(data), `"t":"pane"`):
			sawPane = true
			if !strings.Contains(string(data), `"cols":200`) {
				t.Fatalf("pane message = %s, want the terminal's own grid", data)
			}
		case typ == websocket.MessageText && strings.Contains(string(data), `"full":true`):
			sawFull = true
		case typ == websocket.MessageBinary:
			screen.Write(data)
		}
	}
	if !sawPane || !sawFull {
		t.Fatalf("pane announced %v, full frame %v", sawPane, sawFull)
	}
}
