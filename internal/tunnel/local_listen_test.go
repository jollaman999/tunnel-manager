package tunnel

import (
	"errors"
	"net"
	"syscall"
	"testing"
)

// openEachAddressPair is a loopback pair on a port of no importance: the stub
// listener openEachAddressStub hands back never binds it.
func openEachAddressPair() localPair {
	return localPair{
		v4: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1},
		v6: &net.TCPAddr{IP: net.IPv6loopback, Port: 1},
	}
}

// closedListener is a net.Listener that records being closed and binds nothing.
type closedListener struct {
	closed bool
}

func (l *closedListener) Accept() (net.Conn, error) { return nil, errors.New("not a real listener") }
func (l *closedListener) Addr() net.Addr            { return &net.TCPAddr{} }
func (l *closedListener) Close() error {
	l.closed = true

	return nil
}

// openEachAddressStub returns a listener for each family named in opened and
// the error named in fails for the others, so a test can set which half opens
// and why the other did not without binding a port.
func openEachAddressStub(openedV4, openedV6 *closedListener, errV4, errV6 error) func(string, *net.TCPAddr) (net.Listener, error) {
	return func(network string, _ *net.TCPAddr) (net.Listener, error) {
		if network == "tcp4" {
			if errV4 != nil {
				return nil, errV4
			}

			return openedV4, nil
		}

		if errV6 != nil {
			return nil, errV6
		}

		return openedV6, nil
	}
}

func TestOpenEachAddressOpensOneHalfOnlyWhenTheOtherFamilyIsAbsent(t *testing.T) {
	cases := []struct {
		name      string
		errV4     error
		errV6     error
		wantReach string
	}{
		{"no IPv6, address not available", nil, errAddressNotHere, openReachV4},
		{"no IPv6, family not supported", nil, errFamilyNotHere, openReachV4},
		{"no IPv4, address not available", errAddressNotHere, nil, openReachV6},
		{"no IPv4, family not supported", errFamilyNotHere, nil, openReachV6},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v4, v6 := &closedListener{}, &closedListener{}

			opened, err := openEachAddress(openEachAddressPair(), openEachAddressStub(v4, v6, c.errV4, c.errV6))
			if err != nil {
				t.Fatalf("openEachAddress with the other family absent failed: %v", err)
			}
			if opened.reach != c.wantReach {
				t.Fatalf("open_reach is %q, want %q", opened.reach, c.wantReach)
			}
			if c.wantReach == openReachV4 && opened.v4 != v4 {
				t.Fatal("the IPv4 half was not the one that opened")
			}
			if c.wantReach == openReachV6 && opened.v6 != v6 {
				t.Fatal("the IPv6 half was not the one that opened")
			}
			if opened.refused == nil {
				t.Fatal("the refusal of the half that did not open was not kept")
			}
		})
	}
}

func TestOpenEachAddressFailsAndClosesTheOpenHalfWhenTheOtherIsHeld(t *testing.T) {
	cases := []struct {
		name  string
		errV4 error
		errV6 error
	}{
		{"IPv6 half held", nil, syscall.EADDRINUSE},
		{"IPv4 half held", syscall.EADDRINUSE, nil},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v4, v6 := &closedListener{}, &closedListener{}

			opened, err := openEachAddress(openEachAddressPair(), openEachAddressStub(v4, v6, c.errV4, c.errV6))
			if err == nil {
				t.Fatal("openEachAddress opened one half over a held port, want it to fail")
			}
			if opened != nil {
				t.Fatalf("a failed openEachAddress returned forwards %+v, want nil", opened)
			}

			// The half that did open must not be left listening: it would carry
			// the clients of its family to the target while the held one keeps
			// its own.
			if c.errV4 == nil && !v4.closed {
				t.Fatal("the IPv4 half that opened was left listening after the pair failed")
			}
			if c.errV6 == nil && !v6.closed {
				t.Fatal("the IPv6 half that opened was left listening after the pair failed")
			}
		})
	}
}

func TestOpenEachAddressFailsWhenNeitherOpens(t *testing.T) {
	opened, err := openEachAddress(openEachAddressPair(),
		openEachAddressStub(nil, nil, syscall.EADDRINUSE, syscall.EADDRINUSE))
	if err == nil {
		t.Fatal("openEachAddress with neither half opening did not fail")
	}
	if opened != nil {
		t.Fatalf("a failed openEachAddress returned forwards %+v, want nil", opened)
	}
}

func TestOpenEachAddressOpensBoth(t *testing.T) {
	v4, v6 := &closedListener{}, &closedListener{}

	opened, err := openEachAddress(openEachAddressPair(), openEachAddressStub(v4, v6, nil, nil))
	if err != nil {
		t.Fatalf("openEachAddress with both halves free failed: %v", err)
	}
	if opened.reach != openReachBoth {
		t.Fatalf("open_reach is %q, want %q", opened.reach, openReachBoth)
	}
	if opened.v4 != v4 || opened.v6 != v6 {
		t.Fatal("openEachAddress did not keep both halves")
	}
	if opened.refused != nil {
		t.Fatalf("open_reach both kept a refusal %v, want none", opened.refused)
	}
}

// TestAnAddressThisMachineDoesNotHaveIsReadAsAFamilyItDoesNotCarry is what ::1
// is refused with where IPv6 is off, by an address set aside for documentation:
// the errno is the one the system gives, which on Windows is not the one
// syscall names.
func TestAnAddressThisMachineDoesNotHaveIsReadAsAFamilyItDoesNotCarry(t *testing.T) {
	for network, address := range map[string]string{"tcp4": "203.0.113.1:0", "tcp6": "[2001:db8::1]:0"} {
		listener, err := net.Listen(network, address)
		if err == nil {
			_ = listener.Close()
			t.Logf("%s is an address of this machine, a container network among them", address)

			continue
		}

		if !familyUnavailable(err) {
			t.Errorf("the refusal of %s is not read as an address that is not here: %v", address, err)
		}
	}
}
