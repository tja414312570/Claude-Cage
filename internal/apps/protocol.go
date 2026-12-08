package apps

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// The Hub and a runner exchange one JSON object per line.
//
// Hub to runner: start (once), reply (to a call), cancel.
// Runner to Hub: call (needs a reply), log, step, done (last message).
type message struct {
	T string `json:"t"`

	// start
	Code     string         `json:"code,omitempty"`
	Filename string         `json:"filename,omitempty"`
	Inputs   map[string]any `json:"inputs,omitempty"`
	App      *runApp        `json:"app,omitempty"`

	// call / reply
	ID     int64           `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`

	// log / step
	Level string `json:"level,omitempty"`
	Text  string `json:"text,omitempty"`
	Step  int64  `json:"step,omitempty"`
	State string `json:"state,omitempty"`
	Stack string `json:"stack,omitempty"`
}

type runApp struct {
	Name       string `json:"name"`
	Title      string `json:"title"`
	Version    string `json:"version"`
	Action     string `json:"action"`
	RunID      string `json:"run_id"`
	ClientMode string `json:"client_mode,omitempty"`
	HostMode   string `json:"host_mode,omitempty"`
}

// maxLine bounds one protocol line: a screenshot in base64 plus overhead.
const maxLine = 16 << 20

type wire struct {
	mu  sync.Mutex
	enc *json.Encoder
	sc  *bufio.Scanner
}

func newWire(r io.Reader, w io.Writer) *wire {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), maxLine)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return &wire{enc: enc, sc: sc}
}

func (w *wire) send(m message) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.enc.Encode(m)
}

// read returns the next message, or io.EOF when the other side is gone.
func (w *wire) read() (message, error) {
	for w.sc.Scan() {
		var m message
		if err := json.Unmarshal(w.sc.Bytes(), &m); err != nil {
			return message{}, fmt.Errorf("运行进程协议消息不是有效 JSON：%w", err)
		}
		if m.T == "" {
			return message{}, errors.New("运行进程协议消息缺少类型")
		}
		return m, nil
	}
	if err := w.sc.Err(); err != nil {
		return message{}, err
	}
	return message{}, io.EOF
}
