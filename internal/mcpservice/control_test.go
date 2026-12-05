package mcpservice

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"
)

func testRecord(t *testing.T, server *httptest.Server) Record {
	t.Helper()
	address, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(address.Port())
	if err != nil {
		t.Fatal(err)
	}
	return Record{
		Port: port, PID: os.Getpid(), Token: "local-test-token",
		URL: server.URL + "/mcp", HealthURL: server.URL + "/health",
		Started: time.Now().UTC(),
	}
}

func TestControlRecordHealthAndAuthenticatedShutdown(t *testing.T) {
	shutdown := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(http.StatusOK)
		case "/shutdown":
			shutdown <- r.Header.Get("Authorization")
			w.WriteHeader(http.StatusAccepted)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	record := testRecord(t, server)
	root := t.TempDir()
	if err := Write(root, record); err != nil {
		t.Fatal(err)
	}
	loaded, err := Read(root)
	if err != nil || loaded.URL != record.URL || loaded.Token != record.Token {
		t.Fatalf("read: %+v %v", loaded, err)
	}
	if err := Healthy(context.Background(), loaded); err != nil {
		t.Fatal(err)
	}
	if err := Shutdown(context.Background(), loaded); err != nil {
		t.Fatal(err)
	}
	if got := <-shutdown; got != "Bearer "+record.Token {
		t.Fatalf("authorization = %q", got)
	}
	if err := Remove(root, record.PID); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(root); !os.IsNotExist(err) {
		t.Fatalf("record still exists: %v", err)
	}
}

func TestControlRecordRejectsANetworkListener(t *testing.T) {
	root := t.TempDir()
	record := Record{
		Port: 3001, PID: os.Getpid(), Token: "local-test-token",
		URL: "http://0.0.0.0:3001/mcp", HealthURL: "http://0.0.0.0:3001/health",
		Started: time.Now().UTC(),
	}
	if err := Write(root, record); err != nil {
		t.Fatal(err)
	}
	loaded, err := Read(root)
	if err == nil {
		t.Fatalf("accepted non-loopback record: %+v", loaded)
	}
	if ip := net.ParseIP("127.0.0.1"); !ip.IsLoopback() {
		t.Fatal("test environment does not treat 127.0.0.1 as loopback")
	}
}
