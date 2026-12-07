package hubserver

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/rfb"
)

func (s *Server) livePreviewInstance(r *http.Request) (instances.Instance, error) {
	inst, err := s.Instances.Resolve(r.PathValue("id"))
	if err != nil || inst.ID != r.PathValue("id") {
		return instances.Instance{}, errors.New("实例不存在")
	}
	state, err := s.Instances.Controller.State(r.Context(), s.Instances.Profile(inst))
	if err != nil {
		return inst, err
	}
	if !state.Service || !state.VM {
		return inst, errors.New("实例没有运行")
	}
	return inst, nil
}

// Older Hub pages still check this address before connecting. Authentication
// now terminates in the Hub rather than distributing the guest password.
func (s *Server) instancePreviewCredentials(w http.ResponseWriter, r *http.Request) {
	_, err := s.livePreviewInstance(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	jsonReply(w, map[string]string{"password": ""})
}

type previewSocket struct{ *websocket.Conn }

func (s previewSocket) WriteMessage(kind int, data []byte) error {
	_ = s.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return s.Conn.WriteMessage(kind, data)
}

// instancePreviewVNC allows framebuffer updates without granting control.
func (s *Server) instancePreviewVNC(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != s.origin {
		http.Error(w, "Origin refused", http.StatusForbidden)
		return
	}
	inst, err := s.livePreviewInstance(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	upstream, password, _, err := s.openDesktopVNC(ctx, inst, desktopTarget{Target: "browser"})
	if err != nil {
		http.Error(w, "实时预览连接失败："+err.Error(), http.StatusBadGateway)
		return
	}
	defer upstream.Close()

	upgrader := websocket.Upgrader{
		CheckOrigin: func(request *http.Request) bool {
			return request.Header.Get("Origin") == s.origin
		},
		HandshakeTimeout: 5 * time.Second,
	}
	client, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer client.Close()
	client.SetReadLimit(1 << 20)
	upstream.SetReadLimit(4 << 20)
	deadline, _ := ctx.Deadline()
	_ = client.SetReadDeadline(deadline)
	_ = upstream.SetReadDeadline(deadline)
	browser := rfb.NewSocket(previewSocket{client})
	guest := rfb.NewSocket(previewSocket{upstream})
	if err := rfb.InitPreview(ctx, browser, guest, password); err != nil {
		return
	}
	_ = client.SetReadDeadline(time.Time{})
	_ = upstream.SetReadDeadline(time.Time{})

	done := make(chan struct{}, 2)
	go func() {
		defer func() { done <- struct{}{} }()
		_ = rfb.ForwardPreviewUpdates(guest, browser)
	}()
	go func() {
		defer func() { done <- struct{}{} }()
		_, _ = io.Copy(browser, guest)
	}()

	<-done
	_ = client.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	_ = client.Close()
	_ = upstream.Close()

	select {
	case <-done:
	case <-time.After(time.Second):
	}
}
