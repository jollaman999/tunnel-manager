package tunnel

import (
	"net"
	"runtime"
	"testing"
)

// TestALocalPortHeldOnAnOverlappingAddressIsRefused holds the port on another
// address than the one that is opened, which macOS binds over without a word.
func TestALocalPortHeldOnAnOverlappingAddressIsRefused(t *testing.T) {
	loopback := localPair{v4: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}, v6: &net.TCPAddr{IP: net.IPv6loopback}}
	wildcard := localPair{v4: &net.TCPAddr{IP: net.IPv4zero}, v6: &net.TCPAddr{IP: net.IPv6unspecified}}

	for _, c := range []struct {
		name string
		held string
		pair localPair
	}{
		{"the wildcard over 127.0.0.1", "127.0.0.1:0", wildcard},
		{"127.0.0.1 over the wildcard", "0.0.0.0:0", loopback},
	} {
		t.Run(c.name, func(t *testing.T) {
			if runtime.GOOS == "windows" && c.pair.v4.IP.IsLoopback() {
				t.Skip("Windows gives 127.0.0.1 to the socket that names it, and every client of it then reaches the forward")
			}

			held, err := net.Listen("tcp4", c.held)
			if err != nil {
				t.Fatalf("failed to hold a port on %s: %v", c.held, err)
			}
			defer held.Close()

			port := held.Addr().(*net.TCPAddr).Port
			pair := localPair{
				v4: &net.TCPAddr{IP: c.pair.v4.IP, Port: port},
				v6: &net.TCPAddr{IP: c.pair.v6.IP, Port: port},
			}

			opened, err := openLocalListeners(pair)
			if err != nil {
				return
			}

			for _, listener := range opened.listeners() {
				_ = listener.Close()
			}

			t.Errorf("port %d was opened while another socket held it on %s", port, c.held)
		})
	}
}
