package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cagemcp"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/hubserver"
	"github.com/Lee-xeo/Claude-Cage/internal/mcpservice"
)

const (
	defaultMCPHTTPPort = mcpservice.DefaultPort
	mcpHTTPPortTries   = mcpservice.PortTries
)

func parseMCPPort(args []string) (int, error) {
	port := defaultMCPHTTPPort
	for i := 0; i < len(args); i++ {
		if args[i] != "--port" || i+1 >= len(args) {
			return 0, errors.New("usage: cage mcp http|start [--port 3001]")
		}
		if _, err := fmt.Sscan(args[i+1], &port); err != nil || port < 1 || port > 65535 {
			return 0, errors.New("MCP HTTP port must be between 1 and 65535")
		}
		i++
	}
	return port, nil
}

func newMCPHTTPServer(root string) *cagemcp.Server {
	manager, proxies := hubserver.Managers(root, "")
	return &cagemcp.Server{
		Instances: manager, Proxies: proxies, Root: root,
		UseHubCommands: true,
		Call:           cagemcp.LocalCaller, TargetCall: cagemcp.LocalTargetCaller,
		Request: cagemcp.LocalRequester, DialSocket: cagemcp.LocalSocketDialer,
	}
}

func newMCPHTTPToken() string {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		panic(err)
	}
	return hex.EncodeToString(value)
}

func runMCPHTTP(args []string, stdout, stderr io.Writer) int {
	preferred, err := parseMCPPort(args)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	root, err := instanceRoot()
	if err != nil {
		return fail(err)
	}
	if err = host.ConfigureWindowsRuntime(); err != nil {
		return fail(err)
	}
	listener, port, err := listenMCPHTTP(preferred)
	if err != nil {
		return fail(err)
	}
	token := newMCPHTTPToken()
	server := newMCPHTTPServer(root)
	mux := http.NewServeMux()
	mux.Handle("/mcp", authenticatedMCPHTTP(root, server))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"ok"}`+"\n")
	})
	httpServer := &http.Server{
		Handler: mux, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 2 * time.Minute,
	}
	record := mcpservice.Record{
		Port: port, PID: os.Getpid(), Token: token,
		AuthVersion: 1,
		URL:         fmt.Sprintf("http://127.0.0.1:%d/mcp", port),
		HealthURL:   fmt.Sprintf("http://127.0.0.1:%d/health", port),
		Started:     time.Now().UTC(),
	}
	mux.HandleFunc("POST /shutdown", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		http.Error(w, "shutting down", http.StatusAccepted)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = httpServer.Shutdown(ctx)
		}()
	})
	if err := mcpservice.Write(root, record); err != nil {
		_ = listener.Close()
		return fail(err)
	}
	defer mcpservice.Remove(root, os.Getpid())
	fmt.Fprintf(stderr, "Cage MCP Streamable HTTP: %s\n", record.URL)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	go func() {
		<-ctx.Done()
		shutdown, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_ = httpServer.Shutdown(shutdown)
	}()
	err = httpServer.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) || ctx.Err() != nil {
		return 0
	}
	return fail(err)
}

func authenticatedMCPHTTP(root string, server *cagemcp.Server) http.Handler {
	var mu sync.Mutex
	handlers := make(map[string]http.Handler)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "MCP client credential required", http.StatusUnauthorized)
			return
		}
		client, ok := mcpservice.AuthenticateClient(root, token)
		if !ok {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "MCP client credential invalid or revoked", http.StatusUnauthorized)
			return
		}
		clientID := client.ID
		mu.Lock()
		handler := handlers[clientID]
		if handler == nil {
			handler = server.AuthorizedHTTPHandler(root, func() (mcpservice.Client, bool) {
				return mcpservice.GetClient(root, clientID)
			})
			handlers[clientID] = handler
		}
		mu.Unlock()
		handler.ServeHTTP(w, r)
	})
}

func listenMCPHTTP(preferred int) (net.Listener, int, error) {
	for port := preferred; port < preferred+mcpHTTPPortTries && port <= 65535; port++ {
		listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			return listener, port, nil
		}
	}
	return nil, 0, fmt.Errorf("没有可用的 MCP HTTP 端口（从 %d 开始尝试 %d 个）", preferred, mcpHTTPPortTries)
}

func runMCPHTTPStart(args []string, stdout, stderr io.Writer) int {
	preferred, err := parseMCPPort(args)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	root, err := instanceRoot()
	if err != nil {
		return fail(err)
	}
	exe, err := os.Executable()
	if err != nil {
		return fail(err)
	}
	record, err := mcpservice.Start(context.Background(), root, exe, preferred)
	if err != nil {
		return fail(err)
	}
	_ = json.NewEncoder(stdout).Encode(record)
	return 0
}

func runMCPHTTPStatus(_ []string, stdout, stderr io.Writer) int {
	root, err := instanceRoot()
	if err != nil {
		return fail(err)
	}
	record, ready := mcpservice.Current(context.Background(), root)
	if !ready {
		fmt.Fprintln(stderr, "Cage MCP HTTP service is not running.")
		return 1
	}
	_ = json.NewEncoder(stdout).Encode(record)
	return 0
}

func runMCPHTTPStop(_ []string, stdout, stderr io.Writer) int {
	root, err := instanceRoot()
	if err != nil {
		return fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	stopped, err := mcpservice.Stop(ctx, root)
	if err != nil {
		return fail(err)
	}
	if stopped {
		fmt.Fprintln(stdout, "Cage MCP HTTP service stopped.")
	} else {
		fmt.Fprintln(stdout, "Cage MCP HTTP service is not running.")
	}
	return 0
}

func currentMCPHTTP(root string) (record mcpservice.Record, ready bool) {
	return mcpservice.Current(context.Background(), root)
}
