package hubserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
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

// instancePreviewCredentials returns the per-session VNC password. The Hub
// session and Origin checks already protected this request; no workbench
// input channel or control token is exposed.
func (s *Server) instancePreviewCredentials(w http.ResponseWriter, r *http.Request) {
	inst, err := s.livePreviewInstance(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	controller, err := openDirectController(ctx, s.Instances.Profile(inst))
	if err != nil {
		http.Error(w, "实时预览连接失败："+err.Error(), http.StatusBadGateway)
		return
	}
	raw, _, err := controller.do(ctx, http.MethodGet, "/api/vnc-credentials", nil)
	if err != nil {
		http.Error(w, "实时预览连接失败："+err.Error(), http.StatusBadGateway)
		return
	}
	var credentials desktopCredentials
	if json.Unmarshal(raw, &credentials) != nil || credentials.Password == "" {
		http.Error(w, "实例没有返回实时画面凭证", http.StatusBadGateway)
		return
	}
	jsonReply(w, map[string]string{"password": credentials.Password})
}

// instancePreviewVNC proxies the same RFB stream as the instance window. The
// browser side uses noVNC in view-only mode, and a covering button prevents
// pointer events from reaching the RFB surface.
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
	upstream, _, _, err := s.openDesktopVNC(ctx, inst, desktopTarget{Target: "browser"})
	cancel()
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

	done := make(chan struct{}, 2)
	copyMessages := func(dst, src *websocket.Conn) {
		defer func() { done <- struct{}{} }()
		for {
			kind, data, err := src.ReadMessage()
			if err != nil {
				return
			}
			if kind != websocket.BinaryMessage && kind != websocket.TextMessage {
				continue
			}
			_ = dst.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if dst.WriteMessage(kind, data) != nil {
				return
			}
		}
	}
	go copyMessages(upstream, client)
	go copyMessages(client, upstream)

	<-done
	_ = client.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	_ = client.Close()
	_ = upstream.Close()

	select {
	case <-done:
	case <-time.After(time.Second):
	}
}
