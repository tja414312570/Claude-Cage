package managedproxy

import (
	"net"
	"strconv"
	"testing"
)

func listen(t *testing.T, port int) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Skipf("port %d is not available to the test: %v", port, err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func TestPortFreeSeesAListener(t *testing.T) {
	l := listen(t, 0)
	port := l.Addr().(*net.TCPAddr).Port
	if PortFree(port) {
		t.Errorf("port %d has a listener but was reported free", port)
	}
	l.Close()
	if !PortFree(port) {
		t.Errorf("port %d was released but is reported busy", port)
	}
}

func TestFreePortSkipsPortsInUse(t *testing.T) {
	first := listen(t, fallbackPortFirst)
	defer first.Close()
	got, err := FreePort()
	if err != nil {
		t.Fatal(err)
	}
	if got == fallbackPortFirst {
		t.Errorf("chose %d, which has a listener", got)
	}
	if got < fallbackPortFirst || got > fallbackPortLast {
		t.Errorf("chose %d outside the fallback range", got)
	}
	if !PortFree(got) {
		t.Errorf("chose %d, which is busy", got)
	}
}
