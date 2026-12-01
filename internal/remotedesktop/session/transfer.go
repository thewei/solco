package session

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/thewei/solco/internal/remotedesktop/platform"
	"github.com/thewei/solco/internal/remotedesktop/protocol"
)

// Clipboard images and files (2026-11-15; wire in protocol/transfer.go). The phone moves one image or file at a time
// between its own clipboard / files and the Mac's clipboard, on its own explicit action, in a Full Control session. The
// bytes travel on the `transfer` channel; the files are kept in a private folder of the system's temporary directory
// (an uploaded file stays there for the Mac's clipboard to point at, and is swept a day later). Neither a name nor a
// byte of content is ever logged.

const (
	transferIdle    = 30 * time.Second // no byte for this long: the transfer is dropped
	transferOffered = 60 * time.Second // an offer the phone does not take up
	transferStale   = 24 * time.Hour   // an uploaded file lives this long
)

// TransferLink is what a Link offers when it has the transfer channel (the rtc peer does).
type TransferLink interface {
	SendTransfer(chunk []byte) error
	TransferOpen() bool
}

// TransferNotice tells the Mac's owner that a transfer started, ended, or failed: the phone's name, which way, what kind
// and how big — never a file name or any content.
type TransferNotice struct {
	Device string
	ToMac  bool
	Kind   string
	Size   int64
	Phase  string // "start" | "done" | "failed"
}

type transfer struct {
	id   string
	up   bool // phone → Mac
	kind string
	size int64
	dir  string
	path string

	// up
	file     *os.File
	got      int64
	acked    int64
	endSeen  bool
	finished bool
	ended    bool
	idle     *time.Timer

	// down
	export platform.MediaExport
	ready  bool
	ackIn  chan struct{}
	ackedB int64
	cancel context.CancelFunc
}

func (s *Session) transferRoot() string { return filepath.Join(os.TempDir(), "solco-rd-transfers") }

// sweepTransfers removes what earlier sessions left (once per session, in the background).
func sweepTransfers(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > transferStale {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
}

func (s *Session) transferLink() (TransferLink, bool) {
	s.mu.Lock()
	link := s.link
	s.mu.Unlock()
	tl, ok := link.(TransferLink)
	return tl, ok && tl.TransferOpen()
}

func (s *Session) notifyTransfer(x *transfer, phase string) {
	if s.cfg.OnTransfer != nil {
		s.cfg.OnTransfer(TransferNotice{Device: s.cfg.Device.Name, ToMac: x.up, Kind: x.kind, Size: x.size, Phase: phase})
	}
}

func (s *Session) sendNote(typ, id string, bytes int64, reason string) {
	if b, err := protocol.Marshal(protocol.TransferNote{Type: typ, ID: id, Bytes: bytes, Reason: reason}); err == nil {
		s.send(b)
	}
}

func (s *Session) refuseTransfer(id, reason string) {
	s.sendNote(protocol.TypeTransferRefused, id, 0, reason)
}

// transferAllowed answers whether this session may start a transfer now, else the reason it may not.
func (s *Session) transferAllowed() (platform.ClipboardMedia, string) {
	if s.cfg.Mode != protocol.ModeFullControl {
		return nil, protocol.TransferViewOnly
	}
	media, ok := s.cap.(platform.ClipboardMedia)
	if !ok {
		return nil, protocol.TransferUnsupported
	}
	if _, open := s.transferLink(); !open {
		return nil, protocol.TransferNoChannel
	}
	return media, ""
}

// ---------------------------------------------------------------- phone → Mac

func (s *Session) transferSend(o protocol.TransferOffer) {
	if _, why := s.transferAllowed(); why != "" {
		s.refuseTransfer(o.ID, why)
		return
	}
	if o.Size > protocol.MaxTransferBytes(o.Kind) {
		s.refuseTransfer(o.ID, protocol.TransferTooLarge)
		return
	}
	s.xmu.Lock()
	if s.xfer != nil {
		s.xmu.Unlock()
		s.refuseTransfer(o.ID, protocol.TransferBusy)
		return
	}
	dir := filepath.Join(s.transferRoot(), s.cfg.ID, o.ID)
	name := "image"
	if o.Kind == protocol.TransferFile {
		name = protocol.SafeTransferName(o.Name)
	}
	f, err := s.createTransferFile(dir, name)
	if err != nil {
		s.xmu.Unlock()
		s.refuseTransfer(o.ID, protocol.TransferFailed)
		return
	}
	x := &transfer{id: o.ID, up: true, kind: o.Kind, size: o.Size, dir: dir, path: f.Name(), file: f}
	x.idle = time.AfterFunc(transferIdle, func() { s.dropTransfer(x, protocol.TransferFailed) })
	s.xfer = x
	s.xmu.Unlock()
	s.notifyTransfer(x, "start")
	s.sendNote(protocol.TypeTransferReady, x.id, 0, "")
}

func (s *Session) createTransferFile(dir, name string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
}

// OnTransfer receives one binary chunk of an upload from the transfer channel.
func (s *Session) OnTransfer(chunk []byte) {
	s.xmu.Lock()
	x := s.xfer
	if x == nil || !x.up || x.finished || len(chunk) == 0 {
		s.xmu.Unlock()
		return
	}
	if x.got+int64(len(chunk)) > x.size {
		s.xmu.Unlock()
		s.dropTransfer(x, protocol.TransferTooLarge)
		return
	}
	if _, err := x.file.Write(chunk); err != nil {
		s.xmu.Unlock()
		s.dropTransfer(x, protocol.TransferFailed)
		return
	}
	x.got += int64(len(chunk))
	x.idle.Reset(transferIdle)
	ack := x.got-x.acked >= protocol.TransferWindowBytes/4 || x.got == x.size
	if ack {
		x.acked = x.got
	}
	got, complete := x.got, x.endSeen && x.got == x.size
	if complete {
		x.finished = true
	}
	s.xmu.Unlock()
	if ack {
		s.sendNote(protocol.TypeTransferAck, x.id, got, "")
	}
	if complete {
		go s.finishUpload(x)
	}
}

// transferEnd is the phone saying it sent everything: the clipboard is filled once the last byte is in (the chunks
// travel on another channel, so they may still be on their way).
func (s *Session) transferEnd(n protocol.TransferNote) {
	s.xmu.Lock()
	x := s.xfer
	if x == nil || !x.up || x.id != n.ID || x.finished {
		s.xmu.Unlock()
		return
	}
	if n.Bytes != x.size {
		s.xmu.Unlock()
		s.dropTransfer(x, protocol.TransferFailed)
		return
	}
	x.endSeen = true
	complete := x.got == x.size
	if complete {
		x.finished = true
	}
	s.xmu.Unlock()
	if complete {
		go s.finishUpload(x)
	}
}

func (s *Session) finishUpload(x *transfer) {
	s.xmu.Lock()
	if x.ended {
		s.xmu.Unlock()
		if x.dir != "" {
			_ = os.RemoveAll(x.dir)
		}
		return
	}
	idle := x.idle
	x.idle = nil
	file := x.file
	x.file = nil
	ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
	x.cancel = cancel
	s.xmu.Unlock()
	defer cancel()
	if idle != nil {
		idle.Stop()
	}
	if file != nil {
		_ = file.Close()
	}

	media, ok := s.cap.(platform.ClipboardMedia)
	if !ok {
		if !s.failTransferOnce(x, protocol.TransferUnsupported) && x.dir != "" {
			_ = os.RemoveAll(x.dir)
		}
		return
	}
	if err := media.SetClipboardMedia(ctx, x.kind, x.path); err != nil {
		reason := protocol.TransferFailed
		if errors.Is(err, platform.ErrBadContent) {
			reason = protocol.TransferBadContent
		}
		if !s.failTransferOnce(x, reason) && x.dir != "" {
			_ = os.RemoveAll(x.dir)
		}
		return
	}
	s.xmu.Lock()
	if !s.claimEndLocked(x) {
		s.xmu.Unlock()
		if x.dir != "" {
			_ = os.RemoveAll(x.dir)
		}
		return
	}
	idle, cancelFn, file := detachTransferLocked(x)
	s.xmu.Unlock()
	stopDetached(idle, cancelFn, file)
	if x.kind == protocol.TransferImage && x.dir != "" {
		_ = os.RemoveAll(x.dir) // the clipboard holds the picture itself; a file is pointed at and stays for the sweep
	}
	s.sendNote(protocol.TypeTransferDone, x.id, x.size, "")
	s.notifyTransfer(x, "done")
}

// ---------------------------------------------------------------- Mac → phone

func (s *Session) transferPull(kind string) {
	media, why := s.transferAllowed()
	if why != "" {
		s.refuseTransfer("", why)
		return
	}
	s.xmu.Lock()
	if s.xfer != nil {
		s.xmu.Unlock()
		s.refuseTransfer("", protocol.TransferBusy)
		return
	}
	id := "m" + strconv.FormatUint(uint64(s.xseq.Add(1)), 10)
	x := &transfer{id: id, kind: kind, ackIn: make(chan struct{}, 1)}
	s.xfer = x // the slot is taken while the clipboard is read
	s.xmu.Unlock()

	dir := filepath.Join(s.transferRoot(), s.cfg.ID, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		s.failTransferWith(x, id, protocol.TransferFailed, false)
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	exp, err := media.ExportClipboardMedia(ctx, kind, dir, protocol.MaxTransferBytes(kind))
	cancel()
	if err != nil {
		reason := protocol.TransferFailed
		switch {
		case errors.Is(err, platform.ErrClipboardEmpty):
			reason = protocol.TransferEmpty
		case errors.Is(err, platform.ErrTooLarge):
			reason = protocol.TransferTooLarge
		}
		_ = os.RemoveAll(dir)
		s.failTransferWith(x, "", reason, false)
		return
	}
	s.xmu.Lock()
	if s.xfer != x { // the session ended or the phone cancelled while the clipboard was read
		s.xmu.Unlock()
		_ = os.RemoveAll(dir)
		return
	}
	x.dir, x.path, x.export, x.size = dir, exp.Path, exp, exp.Size
	x.idle = time.AfterFunc(transferOffered, func() { s.dropTransfer(x, protocol.TransferFailed) })
	s.xmu.Unlock()
	if b, err := protocol.Marshal(protocol.TransferOffer{ID: id, Kind: kind, Size: exp.Size, Name: exp.Name, Mime: exp.Mime}); err == nil {
		s.send(b)
	}
	s.notifyTransfer(x, "start")
}

// transferReady: the phone took up the Mac's offer; the chunks start.
func (s *Session) transferReady(n protocol.TransferNote) {
	s.xmu.Lock()
	x := s.xfer
	if x == nil || x.up || x.id != n.ID || x.ready || x.path == "" {
		s.xmu.Unlock()
		return
	}
	x.ready = true
	x.idle.Reset(transferIdle)
	ctx, cancel := context.WithCancel(s.ctx)
	x.cancel = cancel
	s.xmu.Unlock()
	go s.streamDown(ctx, x)
}

func (s *Session) streamDown(ctx context.Context, x *transfer) {
	f, err := os.Open(x.path)
	if err != nil {
		s.failTransfer(x, protocol.TransferFailed)
		return
	}
	defer f.Close()
	link, ok := s.transferLink()
	if !ok {
		s.failTransfer(x, protocol.TransferNoChannel)
		return
	}
	buf := make([]byte, protocol.TransferChunkBytes)
	var sent int64
	for {
		for {
			s.xmu.Lock()
			acked := x.ackedB
			s.xmu.Unlock()
			if sent-acked < protocol.TransferWindowBytes {
				break
			}
			select {
			case <-x.ackIn:
			case <-ctx.Done():
				return
			case <-time.After(transferIdle):
				s.failTransfer(x, protocol.TransferFailed)
				return
			}
		}
		n, err := f.Read(buf)
		if n > 0 {
			if sendErr := link.SendTransfer(buf[:n]); sendErr != nil {
				s.failTransfer(x, protocol.TransferFailed)
				return
			}
			sent += int64(n)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			s.failTransfer(x, protocol.TransferFailed)
			return
		}
	}
	// Everything is out; saving it on the phone may take a while (a big file, a folder to choose): a longer wait for `done`.
	s.xmu.Lock()
	if s.xfer == x && x.idle != nil {
		x.idle.Reset(transferOffered)
	}
	s.xmu.Unlock()
	s.sendNote(protocol.TypeTransferEnd, x.id, sent, "")
}

func (s *Session) transferAck(n protocol.TransferNote) {
	s.xmu.Lock()
	x := s.xfer
	if x == nil || x.up || x.id != n.ID {
		s.xmu.Unlock()
		return
	}
	if n.Bytes > x.ackedB {
		x.ackedB = n.Bytes
	}
	if x.idle != nil {
		x.idle.Reset(transferIdle)
	}
	s.xmu.Unlock()
	select {
	case x.ackIn <- struct{}{}:
	default:
	}
}

// transferDone: the phone saved what the Mac streamed.
func (s *Session) transferDone(n protocol.TransferNote) {
	s.xmu.Lock()
	x := s.xfer
	if x == nil || x.up || x.id != n.ID || !s.claimEndLocked(x) {
		s.xmu.Unlock()
		return
	}
	idle, cancel, file := detachTransferLocked(x)
	s.xmu.Unlock()
	stopDetached(idle, cancel, file)
	if x.dir != "" {
		_ = os.RemoveAll(x.dir)
	}
	s.notifyTransfer(x, "done")
}

// transferCancel: either side gave up (the phone's cancel).
func (s *Session) transferCancel(n protocol.TransferNote) {
	s.xmu.Lock()
	x := s.xfer
	s.xmu.Unlock()
	if x != nil && x.id == n.ID {
		s.dropTransfer(x, "")
	}
}

// ---------------------------------------------------------------- ending one

// claimEndLocked transitions x to its one-shot ended state and detaches it from s.xfer.
// Callers hold s.xmu. Returns false if x was already ended.
func (s *Session) claimEndLocked(x *transfer) bool {
	if x == nil || x.ended {
		return false
	}
	x.ended = true
	if s.xfer == x {
		s.xfer = nil
	}
	return true
}

func detachTransferLocked(x *transfer) (idle *time.Timer, cancel context.CancelFunc, file *os.File) {
	idle, x.idle = x.idle, nil
	cancel, x.cancel = x.cancel, nil
	file, x.file = x.file, nil
	return idle, cancel, file
}

func stopDetached(idle *time.Timer, cancel context.CancelFunc, file *os.File) {
	if idle != nil {
		idle.Stop()
	}
	if cancel != nil {
		cancel()
	}
	if file != nil {
		_ = file.Close()
	}
}

// dropTransfer ends x without a result for it (and tells the phone why when reason is not empty).
func (s *Session) dropTransfer(x *transfer, reason string) {
	s.xmu.Lock()
	if s.xfer != x || !s.claimEndLocked(x) {
		s.xmu.Unlock()
		return
	}
	inFinish := x.up && x.finished
	idle, cancel, file := detachTransferLocked(x)
	s.xmu.Unlock()
	stopDetached(idle, cancel, file)
	// When finishUpload is already running SetClipboardMedia, let it remove x.dir
	// once SetClipboardMedia returns so the temp file is never deleted mid-read.
	if !inFinish && x.dir != "" {
		_ = os.RemoveAll(x.dir)
	}
	if reason != "" {
		s.refuseTransfer(x.id, reason)
		s.notifyTransfer(x, "failed")
	}
}

func (s *Session) failTransfer(x *transfer, reason string) { s.failTransferWith(x, x.id, reason, true) }

func (s *Session) failTransferOnce(x *transfer, reason string) bool {
	return s.failTransferWith(x, x.id, reason, true)
}

func (s *Session) failTransferWith(x *transfer, id, reason string, notify bool) bool {
	s.xmu.Lock()
	if !s.claimEndLocked(x) {
		s.xmu.Unlock()
		return false
	}
	idle, cancel, file := detachTransferLocked(x)
	s.xmu.Unlock()
	stopDetached(idle, cancel, file)
	if x.dir != "" {
		_ = os.RemoveAll(x.dir)
	}
	s.refuseTransfer(id, reason)
	if notify {
		s.notifyTransfer(x, "failed")
	}
	return true
}

// closeTransfers runs in Close: what is in flight is dropped, and the images of this session go (a file stays for the sweep).
func (s *Session) closeTransfers() {
	s.xmu.Lock()
	x := s.xfer
	if !s.claimEndLocked(x) {
		s.xmu.Unlock()
		return
	}
	inFinish := x.up && x.finished
	idle, cancel, file := detachTransferLocked(x)
	s.xmu.Unlock()
	stopDetached(idle, cancel, file)
	if !inFinish && x.dir != "" {
		_ = os.RemoveAll(x.dir)
	}
	s.notifyTransfer(x, "failed")
}
