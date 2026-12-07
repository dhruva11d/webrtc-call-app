package bwe

import (
	"net"
	"strconv"
	"testing"
)

// freeRun finds n consecutive bindable UDP ports; some Windows machines reserve whole ranges.
func freeRun(t *testing.T, n int) int {
	t.Helper()
	for base := 40000; base < 60000; base += 7 {
		var held []net.PacketConn
		ok := true
		for i := 0; i < n; i++ {
			c, err := net.ListenPacket("udp4", net.JoinHostPort("0.0.0.0", strconv.Itoa(base+i)))
			if err != nil {
				ok = false
				break
			}
			held = append(held, c)
		}
		for _, c := range held {
			c.Close()
		}
		if ok {
			return base
		}
	}
	t.Skip("no free run of UDP ports on this machine")
	return 0
}

func TestListenUDPStaysInsideTheConfiguredRange(t *testing.T) {
	PortMin = freeRun(t, 3)
	PortMax = PortMin + 2
	defer func() { PortMin, PortMax = 0, 0 }()
	var conns []net.PacketConn
	defer func() {
		for _, c := range conns {
			c.Close()
		}
	}()
	for i := 0; i < 3; i++ {
		c, err := ListenUDP()
		if err != nil {
			t.Fatalf("socket %d: %v", i, err)
		}
		conns = append(conns, c)
		if p := c.LocalAddr().(*net.UDPAddr).Port; p < PortMin || p > PortMax {
			t.Fatalf("port %d is outside %d-%d", p, PortMin, PortMax)
		}
	}
	if c, err := ListenUDP(); err == nil {
		c.Close()
		t.Fatal("a fourth viewer must be refused when the range holds three ports")
	}
}

func TestListenUDPWithoutARangeUsesAnyPort(t *testing.T) {
	c, err := ListenUDP()
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}
