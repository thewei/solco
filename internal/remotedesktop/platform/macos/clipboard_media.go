package macos

import (
	"context"
	"errors"

	"github.com/thewei/solco/internal/remotedesktop/helperipc"
	"github.com/thewei/solco/internal/remotedesktop/platform"
)

// ClipboardMediaSupported: the helper embedded with this app always has the pasteboard operations.
func (b *Backend) ClipboardMediaSupported() bool {
	ok, _ := b.Available()
	return ok
}

var (
	_ platform.MediaSupport   = (*Backend)(nil)
	_ platform.ClipboardMedia = (*capturer)(nil)
)

func (c *capturer) hasClipboardMedia() bool {
	for _, name := range c.conn.Hello.Capabilities {
		if name == helperipc.CapClipboardMedia {
			return true
		}
	}
	return false
}

// SetClipboardMedia puts the file on the Mac's pasteboard; an image the Mac cannot read is ErrBadContent.
func (c *capturer) SetClipboardMedia(ctx context.Context, kind, path string) error {
	if !c.hasClipboardMedia() {
		return platform.ErrUnsupported
	}
	return mediaErr(c.conn.Call(ctx, helperipc.OpClipboardMediaSet, helperipc.MediaSetArgs{Kind: kind, Path: path}, nil))
}

// ExportClipboardMedia writes the pasteboard's image or first file into dir.
func (c *capturer) ExportClipboardMedia(ctx context.Context, kind, dir string, maxBytes int64) (platform.MediaExport, error) {
	if !c.hasClipboardMedia() {
		return platform.MediaExport{}, platform.ErrUnsupported
	}
	var out helperipc.MediaGetResult
	if err := c.conn.Call(ctx, helperipc.OpClipboardMediaGet, helperipc.MediaGetArgs{Kind: kind, Dir: dir, MaxBytes: maxBytes}, &out); err != nil {
		return platform.MediaExport{}, mediaErr(err)
	}
	return platform.MediaExport{Kind: out.Kind, Path: out.Path, Name: out.Name, Size: out.Size, Mime: out.Mime}, nil
}

// mediaErr maps the helper's pasteboard codes to the platform's sentinels (everything else as any helper failure).
func mediaErr(err error) error {
	var pe *helperipc.ProtocolError
	if errors.As(err, &pe) {
		switch pe.Code {
		case helperipc.CodeClipboardEmpty:
			return platform.ErrClipboardEmpty
		case helperipc.CodeClipboardTooLarge:
			return platform.ErrTooLarge
		case helperipc.CodeClipboardBadContent:
			return platform.ErrBadContent
		}
	}
	return asProtocolErr(err)
}
