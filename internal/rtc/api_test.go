package rtc

import "testing"

func TestOptionsValidate(t *testing.T) {
	cases := []struct {
		o  Options
		ok bool
	}{
		{Options{}, true},
		{Options{UDPPort: 50000}, true},
		{Options{UDPPort: 50000, PublicIP: "203.0.113.7"}, true},
		{Options{UDPPort: 70000}, false},
		{Options{UDPPort: -1}, false},
		{Options{PublicIP: "203.0.113.7"}, false},
		{Options{UDPPort: 50000, PublicIP: "not-an-ip"}, false},
	}
	for _, c := range cases {
		if err := c.o.Validate(); (err == nil) != c.ok {
			t.Errorf("%+v: ok=%v, err=%v", c.o, c.ok, err)
		}
	}
}
