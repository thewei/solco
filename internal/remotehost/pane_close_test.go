package remotehost

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
)

// closerBackend adds the optional pane close to the shared fake; only the tests that opt in see the capability.
type closerBackend struct {
	*fakeBackend
	cmu    sync.Mutex
	closed []string
	err    error
}

func (b *closerBackend) ClosePane(_ context.Context, _, paneID string) error {
	b.cmu.Lock()
	defer b.cmu.Unlock()
	if b.err != nil {
		return b.err
	}
	b.closed = append(b.closed, paneID)
	return nil
}

func closeHarness(t *testing.T) (*harness, *closerBackend) {
	t.Helper()
	h := newHarness(t)
	cb := &closerBackend{fakeBackend: h.back}
	h.srv.opts.Backend = cb
	return h, cb
}

func closePost(t *testing.T, h *harness, pane string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", h.http.URL+"/api/v3/panes/"+pane+"/close", nil)
	req.Header.Set("Authorization", "Bearer "+h.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestPaneCloseClosesOnlyAPaneTheTreeHas(t *testing.T) {
	h, cb := closeHarness(t)
	if resp := closePost(t, h, "w1:p1"); resp.StatusCode != 200 {
		t.Fatalf("close status = %d", resp.StatusCode)
	}
	if len(cb.closed) != 1 || cb.closed[0] != "w1:p1" {
		t.Fatalf("closed = %v", cb.closed)
	}
	if resp := closePost(t, h, "w9:p9"); resp.StatusCode != 404 || len(cb.closed) != 1 {
		t.Fatalf("an unknown pane must be 404 and untouched, got %d, closed %v", resp.StatusCode, cb.closed)
	}
}

func TestPaneCloseRefusalIsRelayedAndNeedsABackendThatCan(t *testing.T) {
	h, cb := closeHarness(t)
	cb.err = errors.New("pane busy")
	if resp := closePost(t, h, "w1:p1"); resp.StatusCode != 409 {
		t.Fatalf("a Herdr refusal must be 409, got %d", resp.StatusCode)
	}

	plain := newHarness(t) // the plain fake cannot close a pane: no route, no capability
	if resp := closePost(t, plain, "w1:p1"); resp.StatusCode != 404 {
		t.Fatalf("a backend without PaneCloser must answer 404, got %d", resp.StatusCode)
	}
	if _, ok := plain.srv.opts.Backend.(PaneCloser); ok {
		t.Fatal("the shared fake must stay without PaneCloser, or every golden gains the capability")
	}
}
