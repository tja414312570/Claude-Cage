package managedproxy

import (
	"fmt"
	"net"
)

// Ports the core falls back to when its saved port is taken by another
// program. They sit between the control services (17777 and up) and the
// default port (17896), clear of the 17900 range that new instances use.
const (
	fallbackPortFirst = 17810
	fallbackPortLast  = 17895
)

// PortFree reports whether the core could listen on the loopback TCP port
// now, the check the core's own start makes.
func PortFree(port int) bool {
	l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

// freeBoth also needs the UDP side, where the core answers SOCKS5 UDP.
func freeBoth(port int) bool {
	tcp, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	defer tcp.Close()
	udp, err := net.ListenPacket("udp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = udp.Close()
	return true
}

// FreePort picks a port for the core that nothing listens on: the first free
// one of the fallback range, or one the system assigns when the range is
// full.
func FreePort() (int, error) {
	for port := fallbackPortFirst; port <= fallbackPortLast; port++ {
		if freeBoth(port) {
			return port, nil
		}
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}
