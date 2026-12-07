package rfb

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// InitPreview terminates the upstream VNC authentication in the Hub. The
// browser has already authenticated to the Hub; its connection never sees
// the guest's VNC password and is always shared with other viewers.
func InitPreview(ctx context.Context, browser, guest io.ReadWriter, password string) error {
	var display []byte
	if _, _, err := authenticate(ctx, guest, password, func(header, name []byte) {
		display = append(append([]byte(nil), header...), name...)
	}); err != nil {
		return err
	}
	const version = "RFB 003.008\n"
	if _, err := io.WriteString(browser, version); err != nil {
		return err
	}
	var hello [12]byte
	if err := readFull(browser, hello[:]); err != nil {
		return err
	}
	if string(hello[:]) != version {
		return errors.New("preview requires RFB 3.8")
	}
	if _, err := browser.Write([]byte{1, 1}); err != nil {
		return err
	}
	var choice [1]byte
	if err := readFull(browser, choice[:]); err != nil {
		return err
	}
	if choice[0] != 1 {
		return errors.New("unsupported preview security type")
	}
	if _, err := browser.Write([]byte{0, 0, 0, 0}); err != nil {
		return err
	}
	if err := readFull(browser, choice[:]); err != nil {
		return err
	}
	_, err := browser.Write(display)
	return err
}

// ForwardPreviewUpdates accepts only display negotiation and update
// requests. It parses the RFB byte stream independently of WebSocket frame
// boundaries. Input, clipboard edits and guest resizing are never forwarded.
func ForwardPreviewUpdates(guest io.Writer, browser io.Reader) error {
	const extendedClipboardEncoding = 0xc0a1e5ce
	const maxDiscardedClipboard = 1 << 20
	var msg [1028]byte
	for {
		if err := readFull(browser, msg[:1]); err != nil {
			return err
		}
		var length int
		switch msg[0] {
		case 0: // SetPixelFormat
			length = 20
		case 2: // SetEncodings
			if err := readFull(browser, msg[1:4]); err != nil {
				return err
			}
			length = 4 + int(binary.BigEndian.Uint16(msg[2:4]))*4
			if length > len(msg) {
				return errors.New("too many preview encodings")
			}
			if err := readFull(browser, msg[4:length]); err != nil {
				return err
			}
			end := 4
			for offset := 4; offset < length; offset += 4 {
				encoding := msg[offset : offset+4]
				if binary.BigEndian.Uint32(encoding) != extendedClipboardEncoding {
					copy(msg[end:end+4], encoding)
					end += 4
				}
			}
			binary.BigEndian.PutUint16(msg[2:4], uint16((end-4)/4))
			if _, err := guest.Write(msg[:end]); err != nil {
				return err
			}
			continue
		case 3, 150: // FramebufferUpdateRequest, EnableContinuousUpdates
			length = 10
		case 6: // ClientCutText, which some viewers also use for negotiation.
			if err := readFull(browser, msg[1:8]); err != nil {
				return err
			}
			size := int64(int32(binary.BigEndian.Uint32(msg[4:8])))
			if size < 0 {
				size = -size
			}
			if size > maxDiscardedClipboard {
				return errors.New("preview clipboard message is too large")
			}
			if _, err := io.CopyN(io.Discard, browser, size); err != nil {
				return err
			}
			continue
		case 248: // ClientFence, a synchronization message with bounded data.
			if err := readFull(browser, msg[1:9]); err != nil {
				return err
			}
			length = 9 + int(msg[8])
			if length > 73 {
				return errors.New("preview fence is too large")
			}
			if err := readFull(browser, msg[9:length]); err != nil {
				return err
			}
			if _, err := guest.Write(msg[:length]); err != nil {
				return err
			}
			continue
		default:
			return fmt.Errorf("message %d is not permitted on a read-only preview", msg[0])
		}
		if err := readFull(browser, msg[1:length]); err != nil {
			return err
		}
		if _, err := guest.Write(msg[:length]); err != nil {
			return err
		}
	}
}
