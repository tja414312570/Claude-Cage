// Package rfb implements the small part of the RFB (VNC) protocol Cage needs
// to capture a display and send pointer and keyboard input. It is shared by
// the MCP server and the Hub so both operate the same framebuffer.
package rfb

import (
	"bytes"
	"context"
	"crypto/des"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"strings"

	"github.com/gorilla/websocket"
)

// Conn is a binary WebSocket carrying RFB bytes.
type Conn interface {
	ReadMessage() (int, []byte, error)
	WriteMessage(int, []byte) error
	Close() error
}

// Socket adapts a WebSocket connection to an io.ReadWriter.
type Socket struct {
	conn Conn
	buf  []byte
}

func NewSocket(conn Conn) *Socket { return &Socket{conn: conn} }

func (c *Socket) Read(data []byte) (int, error) {
	for len(c.buf) == 0 {
		kind, payload, err := c.conn.ReadMessage()
		if err != nil {
			return 0, err
		}
		if kind == websocket.BinaryMessage {
			c.buf = payload
		}
	}
	n := copy(data, c.buf)
	c.buf = c.buf[n:]
	return n, nil
}

func (c *Socket) Write(data []byte) (int, error) {
	if err := c.conn.WriteMessage(websocket.BinaryMessage, data); err != nil {
		return 0, err
	}
	return len(data), nil
}

// Request is one pointer, key or text operation.
type Request struct {
	Action     string
	X          int
	Y          int
	ButtonMask int
	DeltaY     int
	Key        string
	Text       string
	Modifiers  []string
}

func readFull(r io.Reader, data []byte) error {
	_, err := io.ReadFull(r, data)
	return err
}

// Authenticate performs the RFB version, security and display handshake.
func Authenticate(ctx context.Context, rw io.ReadWriter, password string) (uint16, uint16, error) {
	return authenticate(ctx, rw, password, nil)
}

func authenticate(ctx context.Context, rw io.ReadWriter, password string, display func([]byte, []byte)) (uint16, uint16, error) {
	var version [12]byte
	if err := readFull(rw, version[:]); err != nil {
		return 0, 0, err
	}
	text := string(version[:])
	if !strings.HasPrefix(text, "RFB ") || !strings.HasSuffix(text, "\n") {
		return 0, 0, errors.New("invalid VNC protocol header")
	}
	modern := text >= "RFB 003.007"
	if modern {
		if _, err := rw.Write([]byte("RFB 003.008\n")); err != nil {
			return 0, 0, err
		}
		var count [1]byte
		if err := readFull(rw, count[:]); err != nil {
			return 0, 0, err
		}
		if count[0] == 0 {
			return 0, 0, errors.New("VNC server rejected the connection")
		}
		types := make([]byte, int(count[0]))
		if err := readFull(rw, types); err != nil {
			return 0, 0, err
		}
		security := byte(0)
		for _, candidate := range []byte{2, 1} {
			for _, offered := range types {
				if offered == candidate {
					security = candidate
					break
				}
			}
			if security != 0 {
				break
			}
		}
		if security == 0 {
			return 0, 0, errors.New("VNC server offered no supported security type")
		}
		if _, err := rw.Write([]byte{security}); err != nil {
			return 0, 0, err
		}
		if security == 2 {
			var challenge [16]byte
			if err := readFull(rw, challenge[:]); err != nil {
				return 0, 0, err
			}
			response, err := vncResponse(password, challenge[:])
			if err != nil {
				return 0, 0, err
			}
			if _, err = rw.Write(response); err != nil {
				return 0, 0, err
			}
		}
		var result [4]byte
		if err := readFull(rw, result[:]); err != nil {
			return 0, 0, err
		}
		if binary.BigEndian.Uint32(result[:]) != 0 {
			return 0, 0, errors.New("VNC authentication failed")
		}
	} else {
		if _, err := rw.Write([]byte("RFB 003.003\n")); err != nil {
			return 0, 0, err
		}
		var security [4]byte
		if err := readFull(rw, security[:]); err != nil {
			return 0, 0, err
		}
		switch binary.BigEndian.Uint32(security[:]) {
		case 0:
			return 0, 0, errors.New("VNC server rejected the connection")
		case 1:
		case 2:
			var challenge [16]byte
			if err := readFull(rw, challenge[:]); err != nil {
				return 0, 0, err
			}
			response, err := vncResponse(password, challenge[:])
			if err != nil {
				return 0, 0, err
			}
			if _, err = rw.Write(response); err != nil {
				return 0, 0, err
			}
			var result [4]byte
			if err := readFull(rw, result[:]); err != nil {
				return 0, 0, err
			}
			if binary.BigEndian.Uint32(result[:]) != 0 {
				return 0, 0, errors.New("VNC authentication failed")
			}
		default:
			return 0, 0, errors.New("unsupported VNC security type")
		}
	}
	if ctx.Err() != nil {
		return 0, 0, ctx.Err()
	}
	if _, err := rw.Write([]byte{1}); err != nil {
		return 0, 0, err
	}
	var init [24]byte
	if err := readFull(rw, init[:]); err != nil {
		return 0, 0, err
	}
	width := binary.BigEndian.Uint16(init[0:2])
	height := binary.BigEndian.Uint16(init[2:4])
	nameLen := binary.BigEndian.Uint32(init[20:24])
	if nameLen > 1<<20 {
		return 0, 0, errors.New("VNC server sent an invalid name")
	}
	name := make([]byte, nameLen)
	if err := readFull(rw, name); err != nil {
		return 0, 0, err
	}
	if display != nil {
		display(init[:], name)
	}
	return width, height, nil
}

func vncResponse(password string, challenge []byte) ([]byte, error) {
	key := make([]byte, 8)
	copy(key, []byte(password))
	for i := range key {
		key[i] = reverseByte(key[i])
	}
	block, err := des.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if len(challenge) != 16 {
		return nil, errors.New("invalid VNC challenge")
	}
	out := make([]byte, 16)
	block.Encrypt(out[0:8], challenge[0:8])
	block.Encrypt(out[8:16], challenge[8:16])
	return out, nil
}

func reverseByte(value byte) byte {
	value = value>>4 | value<<4
	value = (value&0xcc)>>2 | (value&0x33)<<2
	value = (value&0xaa)>>1 | (value&0x55)<<1
	return value
}

// Capture returns a PNG of the current framebuffer.
func Capture(ctx context.Context, rw io.ReadWriter, password string) ([]byte, error) {
	width, height, err := Authenticate(ctx, rw, password)
	if err != nil {
		return nil, err
	}
	data, _, _, err := CaptureNext(ctx, rw, width, height)
	return data, err
}

// CaptureSize returns a PNG and its display size.
func CaptureSize(ctx context.Context, rw io.ReadWriter, password string) ([]byte, int, int, error) {
	width, height, err := Authenticate(ctx, rw, password)
	if err != nil {
		return nil, 0, 0, err
	}
	return CaptureNext(ctx, rw, width, height)
}

// CaptureNext requests and decodes the next framebuffer update on an already
// authenticated connection. Screenshot polling and input can share one VNC
// connection when each operation is serialized.
func CaptureNext(ctx context.Context, rw io.ReadWriter, width, height uint16) ([]byte, int, int, error) {
	shot, err := captureFramebuffer(ctx, rw, width, height)
	if err != nil {
		return nil, 0, 0, err
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, shot); err != nil {
		return nil, 0, 0, err
	}
	return encoded.Bytes(), int(width), int(height), nil
}

func captureFramebuffer(_ context.Context, rw io.ReadWriter, width, height uint16) (image.Image, error) {
	if width == 0 || height == 0 || width > 8192 || height > 8192 || int(width)*int(height) > 16<<20 {
		return nil, errors.New("unsupported VNC framebuffer size")
	}
	pixelFormat := []byte{
		32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0,
	}
	message := append([]byte{0, 0, 0, 0}, pixelFormat...)
	if _, err := rw.Write(message); err != nil {
		return nil, err
	}
	if _, err := rw.Write([]byte{2, 0, 0, 1, 0, 0, 0, 0}); err != nil {
		return nil, err
	}
	if _, err := rw.Write([]byte{3, 0, 0, 0, 0, 0, byte(width >> 8), byte(width), byte(height >> 8), byte(height)}); err != nil {
		return nil, err
	}
	shot := image.NewNRGBA(image.Rect(0, 0, int(width), int(height)))
	for {
		var kind [1]byte
		if err := readFull(rw, kind[:]); err != nil {
			return nil, err
		}
		switch kind[0] {
		case 0:
			var header [3]byte
			if err := readFull(rw, header[:]); err != nil {
				return nil, err
			}
			rects := int(binary.BigEndian.Uint16(header[1:3]))
			for range rects {
				var rect [12]byte
				if err := readFull(rw, rect[:]); err != nil {
					return nil, err
				}
				x := int(binary.BigEndian.Uint16(rect[0:2]))
				y := int(binary.BigEndian.Uint16(rect[2:4]))
				w := int(binary.BigEndian.Uint16(rect[4:6]))
				h := int(binary.BigEndian.Uint16(rect[6:8]))
				encoding := int32(binary.BigEndian.Uint32(rect[8:12]))
				if encoding != 0 {
					return nil, fmt.Errorf("unsupported VNC rectangle encoding %d", encoding)
				}
				if w < 0 || h < 0 || x+w > shot.Bounds().Dx() || y+h > shot.Bounds().Dy() || w*h > 64<<20 {
					return nil, errors.New("VNC rectangle is outside the display")
				}
				pixels := make([]byte, w*h*4)
				if err := readFull(rw, pixels); err != nil {
					return nil, err
				}
				for py := 0; py < h; py++ {
					for px := 0; px < w; px++ {
						i := (py*w + px) * 4
						offset := shot.PixOffset(x+px, y+py)
						shot.Pix[offset] = pixels[i+2]
						shot.Pix[offset+1] = pixels[i+1]
						shot.Pix[offset+2] = pixels[i]
						shot.Pix[offset+3] = 255
					}
				}
			}
			return shot, nil
		case 1:
			var header [5]byte
			if err := readFull(rw, header[:]); err != nil {
				return nil, err
			}
			count := int(binary.BigEndian.Uint16(header[3:5]))
			if err := readFull(rw, make([]byte, count*6)); err != nil {
				return nil, err
			}
		case 2:
		case 3:
			var header [7]byte
			if err := readFull(rw, header[:]); err != nil {
				return nil, err
			}
			clipLen := int64(binary.BigEndian.Uint32(header[3:7]))
			if clipLen > 4<<20 {
				return nil, errors.New("剪贴板数据过大")
			}
			if err := readFull(rw, make([]byte, int(clipLen))); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unsupported VNC message %d", kind[0])
		}
	}
}

// Input performs one pointer or keyboard operation on an authenticated display.
func Input(rw io.ReadWriter, password string, in Request) error {
	if _, _, err := Authenticate(context.Background(), rw, password); err != nil {
		return err
	}
	return SendInput(rw, in)
}

// SendInput writes one input operation to an already authenticated display.
func SendInput(rw io.ReadWriter, in Request) error {
	sendInput := func(mask uint8) error {
		var message [6]byte
		message[0] = 5
		message[1] = mask
		binary.BigEndian.PutUint16(message[2:4], uint16(in.X))
		binary.BigEndian.PutUint16(message[4:6], uint16(in.Y))
		_, err := rw.Write(message[:])
		return err
	}
	sendKey := func(keysym uint32, down bool) error {
		var message [8]byte
		message[0] = 4
		if down {
			message[1] = 1
		}
		binary.BigEndian.PutUint32(message[4:8], keysym)
		_, err := rw.Write(message[:])
		return err
	}
	switch in.Action {
	case "click":
		if in.X < 0 || in.Y < 0 || in.X > 8191 || in.Y > 8191 {
			return errors.New("pointer coordinates are outside the display")
		}
		mask := in.ButtonMask
		if mask == 0 {
			mask = 1
		}
		if mask < 1 || mask > 7 {
			return errors.New("button_mask must be between 1 and 7")
		}
		if err := sendInput(uint8(mask)); err != nil {
			return err
		}
		return sendInput(0)
	case "pointer":
		if in.X < 0 || in.Y < 0 || in.X > 8191 || in.Y > 8191 || in.ButtonMask < 0 || in.ButtonMask > 7 {
			return errors.New("invalid pointer coordinates or button_mask")
		}
		return sendInput(uint8(in.ButtonMask))
	case "scroll":
		if in.X < 0 || in.Y < 0 || in.X > 8191 || in.Y > 8191 || in.DeltaY == 0 {
			return errors.New("invalid scroll position or delta_y")
		}
		button := uint8(8)
		steps := in.DeltaY
		if steps < 0 {
			button, steps = 16, -steps
		}
		steps = min(steps, 100)
		for i := 0; i < steps; i++ {
			if err := sendInput(button); err != nil {
				return err
			}
			if err := sendInput(0); err != nil {
				return err
			}
		}
		return nil
	case "key":
		keysym, shift, err := KeySym(in.Key)
		if err != nil {
			return err
		}
		modifiers := in.Modifiers
		if shift {
			modifiers = append(append([]string(nil), modifiers...), "shift")
		}
		return sendKeyChord(sendKey, keysym, modifiers)
	case "text":
		if in.Text == "" || len(in.Text) > 4096 {
			return errors.New("text must contain 1-4096 bytes")
		}
		for _, r := range in.Text {
			keysym, shift, err := KeySym(string(r))
			if err != nil {
				return err
			}
			modifiers := in.Modifiers
			if shift {
				modifiers = append(append([]string(nil), modifiers...), "shift")
			}
			if err := sendKeyChord(sendKey, keysym, modifiers); err != nil {
				return err
			}
		}
		return nil
	default:
		return errors.New("action must be click, pointer, scroll, key or text")
	}
}

func sendKeyChord(send func(uint32, bool) error, keysym uint32, modifiers []string) error {
	var down []uint32
	for _, modifier := range modifiers {
		switch strings.ToLower(modifier) {
		case "ctrl":
			down = append(down, 0xffe3)
		case "shift":
			down = append(down, 0xffe1)
		case "alt":
			down = append(down, 0xffe9)
		default:
			return fmt.Errorf("unknown modifier %q", modifier)
		}
	}
	for _, key := range down {
		if err := send(key, true); err != nil {
			return err
		}
	}
	if err := send(keysym, true); err != nil {
		return err
	}
	if err := send(keysym, false); err != nil {
		return err
	}
	for i := len(down) - 1; i >= 0; i-- {
		if err := send(down[i], false); err != nil {
			return err
		}
	}
	return nil
}

// KeySym converts a character or named key to an X11 keysym.
func KeySym(key string) (uint32, bool, error) {
	named := map[string]uint32{
		"enter": 0xff0d, "return": 0xff0d, "tab": 0xff09, "escape": 0xff1b, "esc": 0xff1b,
		"backspace": 0xff08, "delete": 0xffff, "home": 0xff50, "end": 0xff57,
		"pageup": 0xff55, "pagedown": 0xff56, "up": 0xff52, "down": 0xff54,
		"left": 0xff51, "right": 0xff53, "space": 0x20,
	}
	if value, ok := named[strings.ToLower(key)]; ok {
		return value, false, nil
	}
	runes := []rune(key)
	if len(runes) != 1 {
		return 0, false, errors.New("key must be one character or a supported key name")
	}
	r := runes[0]
	switch r {
	case '\n', '\r':
		return 0xff0d, false, nil
	case '\t':
		return 0xff09, false, nil
	}
	shifted := map[rune]rune{
		'!': '1', '@': '2', '#': '3', '$': '4', '%': '5', '^': '6', '&': '7', '*': '8',
		'(': '9', ')': '0', '_': '-', '+': '=', '{': '[', '}': ']', '|': '\\', ':': ';',
		'"': '\'', '<': ',', '>': '.', '?': '/', '~': '`',
	}
	if base, ok := shifted[r]; ok {
		return uint32(base), true, nil
	}
	if r >= 'A' && r <= 'Z' {
		return uint32(r + ('a' - 'A')), true, nil
	}
	return uint32(r), false, nil
}
