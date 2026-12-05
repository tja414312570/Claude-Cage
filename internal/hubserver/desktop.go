package hubserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/rfb"
)

type desktopTarget struct {
	Target string `json:"target"`
	ID     string `json:"id"`
	Plugin string `json:"plugin"`
	App    string `json:"app"`
}

type desktopInput struct {
	desktopTarget
	Action     string   `json:"action"`
	X          int      `json:"x"`
	Y          int      `json:"y"`
	ButtonMask int      `json:"button_mask"`
	DeltaY     int      `json:"delta_y"`
	Key        string   `json:"key"`
	Text       string   `json:"text"`
	Modifiers  []string `json:"modifiers"`
}

type desktopCredentials struct {
	Password string `json:"password"`
}

func (s *Server) desktopBase(in desktopTarget) (base, key string, err error) {
	target := strings.ToLower(strings.TrimSpace(in.Target))
	switch target {
	case "", "browser":
		return "", "browser", nil
	case "claude":
		return "/api/claude-desktop", "claude", nil
	case "account":
		if !appPathPart.MatchString(in.ID) {
			return "", "", errors.New("账户桌面标识无效")
		}
		return "/api/desktop-instances/" + url.PathEscape(in.ID), "account:" + in.ID, nil
	case "app":
		if !appPathPart.MatchString(in.Plugin) || !appPathPart.MatchString(in.App) {
			return "", "", errors.New("插件应用标识无效")
		}
		return "/api/desktop-apps/" + url.PathEscape(in.Plugin) + "/" + url.PathEscape(in.App), "app:" + in.Plugin + "/" + in.App, nil
	default:
		return "", "", errors.New("桌面目标必须是 browser、claude、account 或 app")
	}
}

func (s *Server) desktopOperationLock(key string) *sync.Mutex {
	s.desktopMu.Lock()
	defer s.desktopMu.Unlock()
	if s.desktopLocks == nil {
		s.desktopLocks = map[string]*sync.Mutex{}
	}
	if lock := s.desktopLocks[key]; lock != nil {
		return lock
	}
	lock := &sync.Mutex{}
	s.desktopLocks[key] = lock
	return lock
}

func (s *Server) openDesktopVNC(ctx context.Context, inst instances.Instance, target desktopTarget) (*websocket.Conn, string, string, error) {
	base, key, err := s.desktopBase(target)
	if err != nil {
		return nil, "", "", err
	}
	controller, err := openDirectController(ctx, s.Instances.Profile(inst))
	if err != nil {
		return nil, "", "", err
	}
	credentialsPath, vncPath := "/api/vnc-credentials", "/api/vnc"
	if base != "" {
		credentialsPath, vncPath = base+"/vnc-credentials", base+"/vnc"
	}
	raw, _, err := controller.do(ctx, http.MethodGet, credentialsPath, nil)
	if err != nil {
		return nil, "", "", err
	}
	var credentials desktopCredentials
	if json.Unmarshal(raw, &credentials) != nil || credentials.Password == "" {
		return nil, "", "", errors.New("实例桌面没有返回 VNC 凭证")
	}
	conn, err := dialControllerVNC(ctx, controller, vncPath)
	if err != nil {
		return nil, "", "", err
	}
	return conn, credentials.Password, key, nil
}

func dialControllerVNC(ctx context.Context, c *directController, path string) (*websocket.Conn, error) {
	origin, err := url.Parse(c.origin)
	if err != nil {
		return nil, err
	}
	origin.Scheme = "ws"
	origin.Path = path
	headers := http.Header{}
	headers.Set("Origin", c.origin)
	if cookies := c.client.Jar.Cookies(mustHTTPURL(c.origin)); len(cookies) > 0 {
		headers.Set("Cookie", cookieHeader(cookies))
	}
	conn, response, err := websocket.DefaultDialer.DialContext(ctx, origin.String(), headers)
	if err != nil {
		if response != nil {
			return nil, fmt.Errorf("桌面连接失败（HTTP %d）：%w", response.StatusCode, err)
		}
		return nil, err
	}
	conn.SetReadLimit(4 << 20)
	return conn, nil
}

func mustHTTPURL(raw string) *url.URL {
	u, _ := url.Parse(raw)
	return u
}

func cookieHeader(cookies []*http.Cookie) string {
	parts := make([]string, 0, len(cookies))
	for _, cookie := range cookies {
		parts = append(parts, cookie.Name+"="+cookie.Value)
	}
	return strings.Join(parts, "; ")
}

func closeDesktopSocket(conn *websocket.Conn) {
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	_ = conn.Close()
}

func (s *Server) instanceDesktop(w http.ResponseWriter, r *http.Request) {
	inst, err := s.Instances.Resolve(r.PathValue("id"))
	if err != nil || inst.ID != r.PathValue("id") {
		http.NotFound(w, r)
		return
	}
	target := desktopTarget{
		Target: r.URL.Query().Get("target"),
		ID:     r.URL.Query().Get("id"),
		Plugin: r.URL.Query().Get("plugin"),
		App:    r.URL.Query().Get("app"),
	}
	_, key, err := s.desktopBase(target)
	if err != nil {
		requestError(w, err)
		return
	}
	lock := s.desktopOperationLock(inst.ID + "|" + key)
	lock.Lock()
	defer lock.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var data []byte
	var width, height int
	for attempt := 0; attempt < 5; attempt++ {
		conn, password, _, openErr := s.openDesktopVNC(ctx, inst, target)
		if openErr != nil {
			err = openErr
		} else {
			stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
			data, width, height, err = rfb.CaptureSize(ctx, rfb.NewSocket(conn), password)
			stop()
			closeDesktopSocket(conn)
		}
		if err == nil || attempt == 4 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err != nil {
		requestError(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Cage-Display-Width", fmt.Sprintf("%d", width))
	w.Header().Set("X-Cage-Display-Height", fmt.Sprintf("%d", height))
	_, _ = w.Write(data)
}

func (s *Server) instanceDesktopInput(w http.ResponseWriter, r *http.Request) {
	inst, err := s.Instances.Resolve(r.PathValue("id"))
	if err != nil || inst.ID != r.PathValue("id") {
		http.NotFound(w, r)
		return
	}
	var in desktopInput
	if !readJSON(w, r, &in, 64<<10) {
		return
	}
	_, key, err := s.desktopBase(in.desktopTarget)
	if err != nil {
		requestError(w, err)
		return
	}
	lock := s.desktopOperationLock(inst.ID + "|" + key)
	lock.Lock()
	defer lock.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	for attempt := 0; attempt < 5; attempt++ {
		conn, password, _, openErr := s.openDesktopVNC(ctx, inst, in.desktopTarget)
		if openErr != nil {
			err = openErr
		} else {
			stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
			err = rfb.Input(rfb.NewSocket(conn), password, rfb.Request{
				Action: in.Action, X: in.X, Y: in.Y, ButtonMask: in.ButtonMask,
				DeltaY: in.DeltaY, Key: in.Key, Text: in.Text, Modifiers: in.Modifiers,
			})
			stop()
			closeDesktopSocket(conn)
		}
		if err == nil || attempt == 4 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]bool{"ok": true})
}
