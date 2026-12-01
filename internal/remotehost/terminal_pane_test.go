package remotehost

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/thewei/solco/internal/herdr"
)

/**
 * [INPUT]: server_test.go 的 harness/fakeBackend、herdr.Layout
 * [OUTPUT]: 终端流 `pane` 消息的测试：布局已知时首条文本帧、布局未知时无该帧、窗格被改尺寸时补发、栅格夹紧到流的上下限
 * [POS]: 手机只镜像 Mac 窗格栅格才能看全 Herdr observer 的左上窗口；Host 负责告知尺寸
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

func layoutProjection(width, height uint16) herdr.Projection {
	p := fixtureProjection()
	p.Layouts = []herdr.Layout{{TabID: "w1:t1", Panes: []herdr.LayoutPane{
		{PaneID: "w1:p2", Rect: herdr.LayoutRect{Width: width, Height: height}},
	}}}
	return p
}

type paneMessage struct {
	T    string `json:"t"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

func readPane(t *testing.T, raw []byte) paneMessage {
	t.Helper()
	var m paneMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestTerminalAnnouncesThePaneGridFirst(t *testing.T) {
	h := newHarness(t)
	h.back.set(layoutProjection(120, 40))
	conn, _, err := h.dial("/api/v3/terminals/term_b/stream?cols=51&rows=19", true)
	if err != nil {
		t.Fatal(err)
	}
	if got := readPane(t, readRaw(t, conn)); got != (paneMessage{T: "pane", Cols: 120, Rows: 40}) {
		t.Fatalf("first message = %+v, want the 120x40 pane grid", got)
	}
	if head := readPane(t, readRaw(t, conn)); head.T != "frame" {
		t.Fatalf("second message = %+v, want the frame header", head)
	}
}

func TestTerminalWithoutALayoutSendsNoPaneMessage(t *testing.T) {
	h := newHarness(t)
	conn, _, err := h.dial("/api/v3/terminals/term_b/stream?cols=51&rows=19", true)
	if err != nil {
		t.Fatal(err)
	}
	if head := readPane(t, readRaw(t, conn)); head.T != "frame" {
		t.Fatalf("first message = %+v, want the frame header (no layout known)", head)
	}
}

func TestTerminalReannouncesAResizedPane(t *testing.T) {
	h := newHarness(t)
	h.srv.paneWatch = 20 * time.Millisecond
	h.back.set(layoutProjection(120, 40))
	conn, _, err := h.dial("/api/v3/terminals/term_b/stream?cols=51&rows=19", true)
	if err != nil {
		t.Fatal(err)
	}
	readRaw(t, conn) // pane 120x40
	readRaw(t, conn) // frame header
	readBinary(t, conn)
	h.back.set(layoutProjection(90, 30))
	got := readPane(t, readRaw(t, conn))
	if got != (paneMessage{T: "pane", Cols: 90, Rows: 30}) {
		t.Fatalf("after the desktop resized the pane = %+v, want 90x30", got)
	}
}

func TestPaneGridIsClampedToTheStreamLimits(t *testing.T) {
	h := newHarness(t)
	h.back.set(layoutProjection(900, 2))
	g, ok := h.srv.paneGrid("default", "w1:p2")
	if !ok || g.cols != maxCols || g.rows != minRows {
		t.Fatalf("paneGrid = %+v, %v; want %dx%d", g, ok, maxCols, minRows)
	}
}

func TestTermConnSerializesFramePairsAgainstConcurrentWrites(t *testing.T) {
	const pairs = 100
	const pongs = 100
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		tc := &termConn{Conn: conn}
		ctx := r.Context()
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			head := []byte(`{"t":"frame","seq":1}`)
			body := []byte("ansi-payload")
			for i := 0; i < pairs; i++ {
				if tc.writeFramePair(ctx, head, body) != nil {
					return
				}
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < pongs; i++ {
				if tc.writeJSON(ctx, map[string]string{"t": "pong"}) != nil {
					return
				}
			}
		}()
		wg.Wait()
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseNow()

	gotPairs, gotPongs := 0, 0
	for gotPairs < pairs || gotPongs < pongs {
		typ, data, err := client.Read(ctx)
		if err != nil {
			t.Fatalf("read failed after pairs=%d pongs=%d: %v", gotPairs, gotPongs, err)
		}
		if typ != websocket.MessageText {
			t.Fatalf("unexpected non-text frame before header: %v", typ)
		}
		var msg struct {
			T string `json:"t"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			t.Fatal(err)
		}
		switch msg.T {
		case "pong":
			gotPongs++
		case "frame":
			btyp, _, err := client.Read(ctx)
			if err != nil {
				t.Fatalf("read binary payload failed: %v", err)
			}
			if btyp != websocket.MessageBinary {
				t.Fatalf("frame header followed by %v instead of binary payload (interleaved write!)", btyp)
			}
			gotPairs++
		default:
			t.Fatalf("unexpected frame type %q", msg.T)
		}
	}
}
