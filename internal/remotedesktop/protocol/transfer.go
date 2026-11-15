package protocol

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Clipboard images and files (2026-11-15). Only on a Full Control session and only on an explicit action of the phone's
// user: nothing is ever synced by itself. The bytes travel on their own reliable `transfer` data channel in small binary
// chunks (so a 50 MiB file never delays a key press on the control channel); the control channel carries these small
// JSON messages around them. One transfer at a time per session. Names and contents never reach a log.
//
//	phone → Mac   transfer.send {id,kind,size,name?,mime?}   I want to put this on the Mac's clipboard
//	Mac → phone   transfer.ready {id} | transfer.refused {id,reason}
//	phone → Mac   (chunks on the transfer channel)  then transfer.end {id,bytes}
//	Mac → phone   transfer.ack {id,bytes} as bytes arrive (the phone keeps a bounded window in flight), then
//	              transfer.done {id} once the clipboard holds it, or transfer.refused {id,reason}
//
//	phone → Mac   transfer.pull {kind}                       give me what the Mac's clipboard holds
//	Mac → phone   transfer.offer {id,kind,size,name?,mime?} | transfer.refused {reason:"empty"|…}
//	phone → Mac   transfer.ready {id}     the phone accepts; Mac streams chunks, then transfer.end {id,bytes}
//	phone → Mac   transfer.ack {id,bytes} as bytes arrive; transfer.done {id} when it is saved
//	either side   transfer.cancel {id}

const (
	TypeTransferSend    = "transfer.send"
	TypeTransferPull    = "transfer.pull"
	TypeTransferOffer   = "transfer.offer"
	TypeTransferReady   = "transfer.ready"
	TypeTransferEnd     = "transfer.end"
	TypeTransferAck     = "transfer.ack"
	TypeTransferDone    = "transfer.done"
	TypeTransferRefused = "transfer.refused"
	TypeTransferCancel  = "transfer.cancel"
)

// Kinds of clipboard content that can travel.
const (
	TransferImage = "image"
	TransferFile  = "file"
)

// Limits (2026-11-15 decision): an image is at most 8 MiB, a file at most 50 MiB; chunks are small enough for any
// SCTP stack, and only a bounded number of unacknowledged bytes are ever in flight.
const (
	MaxTransferImageBytes = 8 << 20
	MaxTransferFileBytes  = 50 << 20
	TransferChunkBytes    = 16 << 10
	TransferWindowBytes   = 256 << 10
	// ChannelTransfer is the label of the data channel the chunks travel on.
	ChannelTransfer = "transfer"
)

// Why a transfer did not happen. Stable words, never content.
const (
	TransferViewOnly    = "view_only"   // only a Full Control session may move clipboard content
	TransferBusy        = "busy"        // one transfer at a time
	TransferTooLarge    = "too_large"   // over the limit for its kind
	TransferEmpty       = "empty"       // the Mac's clipboard holds no such thing
	TransferUnsupported = "unsupported" // this Mac cannot (no helper, an older helper)
	TransferBadContent  = "bad_content" // the bytes are not an image the Mac can read
	TransferFailed      = "failed"      // anything else
	TransferNoChannel   = "no_channel"  // the transfer channel is not open
)

// TransferOffer names one piece of content: `transfer.send` from the phone, `transfer.offer` from the Mac.
type TransferOffer struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Size int64  `json:"size"`
	// Name is the file's name (a file only). It is the user's content: it is used to name the file and never logged.
	Name string `json:"name,omitempty"`
	Mime string `json:"mime,omitempty"`
}

// TransferPull is `transfer.pull`: the phone asks for the Mac's clipboard image or file.
type TransferPull struct {
	Type string `json:"type"`
	Kind string `json:"kind"`
}

// TransferNote is every other transfer message: ready, ack, end, done, refused, cancel.
type TransferNote struct {
	Type   string `json:"type"`
	ID     string `json:"id,omitempty"`
	Bytes  int64  `json:"bytes,omitempty"`
	Reason string `json:"reason,omitempty"`
}

var transferIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// ValidTransferKind reports whether kind is one of the two.
func ValidTransferKind(kind string) bool { return kind == TransferImage || kind == TransferFile }

// MaxTransferBytes is the limit for kind (0 for an unknown kind).
func MaxTransferBytes(kind string) int64 {
	switch kind {
	case TransferImage:
		return MaxTransferImageBytes
	case TransferFile:
		return MaxTransferFileBytes
	}
	return 0
}

// Valid bounds an offer a peer sent: a known kind, a size within its limit, a sane id, name and mime. Too large is a
// refusal with its own reason, so the size limit is checked by the caller; here only an impossible size fails.
func (o TransferOffer) Valid() bool {
	return transferIDPattern.MatchString(o.ID) && ValidTransferKind(o.Kind) && o.Size > 0 && len(o.Name) <= 255 && utf8.ValidString(o.Name) && len(o.Mime) <= 100
}

// SafeTransferName turns a name the peer chose into a file name that cannot leave its folder: the last path element,
// no control characters, no leading dots, at most 120 bytes; "file" when nothing is left.
func SafeTransferName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == ':' {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimLeft(strings.TrimSpace(b.String()), ".")
	for len(out) > 120 {
		_, size := utf8.DecodeLastRuneInString(out)
		out = out[:len(out)-size]
	}
	if out == "" {
		return "file"
	}
	return out
}

func decodeTransfer(typ string, data []byte) (any, bool, error) {
	switch typ {
	case TypeTransferSend:
		var o TransferOffer
		if err := json.Unmarshal(data, &o); err != nil || !o.Valid() {
			return nil, true, Errf(CodeBadRequest, "malformed %s", typ)
		}
		return &o, true, nil
	case TypeTransferPull:
		var p TransferPull
		if err := json.Unmarshal(data, &p); err != nil || !ValidTransferKind(p.Kind) {
			return nil, true, Errf(CodeBadRequest, "malformed %s", typ)
		}
		return &p, true, nil
	case TypeTransferReady, TypeTransferEnd, TypeTransferAck, TypeTransferDone, TypeTransferCancel:
		var n TransferNote
		if err := json.Unmarshal(data, &n); err != nil || !transferIDPattern.MatchString(n.ID) || n.Bytes < 0 {
			return nil, true, Errf(CodeBadRequest, "malformed %s", typ)
		}
		return &n, true, nil
	}
	return nil, false, nil
}
