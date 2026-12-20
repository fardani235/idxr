package httpapi

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
)

func addrs(list ...string) Lookup {
	return func(context.Context, string) ([]netip.Addr, error) {
		out := make([]netip.Addr, len(list))
		for i, a := range list {
			out[i] = netip.MustParseAddr(a)
		}
		return out, nil
	}
}

// local-api-mcp 1.2: --listen takes 127.0.0.1, [::1], or a name that
// resolves only to them, and refuses everything else without listening.
func TestResolveListen(t *testing.T) {
	ctx := context.Background()
	never := func(context.Context, string) ([]netip.Addr, error) {
		t.Fatal("an address literal was resolved")
		return nil, nil
	}
	ok := []struct {
		listen string
		lookup Lookup
		want   string
	}{
		{DefaultListen, never, "127.0.0.1:0"},
		{"127.0.0.1:8080", never, "127.0.0.1:8080"},
		{"[::1]:0", never, "[::1]:0"},
		{"[::1]:65535", never, "[::1]:65535"},
		{"[::ffff:127.0.0.1]:9", never, "127.0.0.1:9"},
		{"localhost:0", addrs("127.0.0.1"), "127.0.0.1:0"},
		{"localhost:7", addrs("::1"), "[::1]:7"},
		{"localhost:7", addrs("::1", "127.0.0.1"), "127.0.0.1:7"},
		{"me.example:7", addrs("127.0.0.1", "127.0.0.1"), "127.0.0.1:7"},
	}
	for _, c := range ok {
		got, err := ResolveListen(ctx, c.listen, c.lookup)
		if err != nil || got.String() != c.want {
			t.Errorf("%s: %v %v, want %s", c.listen, got, err, c.want)
		}
	}
	if DefaultListen != "127.0.0.1:0" {
		t.Fatalf("the default is %s", DefaultListen)
	}

	failing := func(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("no such host") }
	bad := []struct {
		name, listen string
		lookup       Lookup
	}{
		{"every IPv4 interface", "0.0.0.0:8080", never},
		{"every IPv6 interface", "[::]:8080", never},
		{"no host", ":8080", never},
		{"another loopback address", "127.0.0.2:0", never},
		{"the last loopback address", "127.255.255.255:0", never},
		{"a private address", "192.168.1.10:8080", never},
		{"a public address", "93.184.216.34:8080", never},
		{"a public IPv6 address", "[2001:db8::1]:8080", never},
		{"a link-local address with a zone", "[fe80::1%lo]:8080", never},
		{"the IPv6 loopback with a zone", "[::1%lo]:8080", never},
		{"an IPv4-mapped public address", "[::ffff:93.184.216.34]:80", never},
		{"no port", "127.0.0.1", never},
		{"an empty port", "127.0.0.1:", never},
		{"a port that is not a number", "127.0.0.1:http", never},
		{"a negative port", "127.0.0.1:-1", never},
		{"a signed port", "127.0.0.1:+80", never},
		{"a port too large", "127.0.0.1:65536", never},
		{"nothing", "", never},
		{"a URL", "http://127.0.0.1:80", never},
		{"a name that resolves elsewhere", "host.example:0", addrs("93.184.216.34")},
		{"a name that resolves to another loopback address", "host.example:0", addrs("127.0.0.2")},
		{"a name with one other address", "host.example:0", addrs("127.0.0.1", "10.0.0.1")},
		{"a name with one other address last", "host.example:0", addrs("::1", "127.0.0.1", "::2")},
		{"a name with no address", "host.example:0", addrs()},
		{"a name that does not resolve", "host.example:0", failing},
	}
	for _, c := range bad {
		got, err := ResolveListen(ctx, c.listen, c.lookup)
		if err == nil {
			t.Errorf("%s: %q accepted as %v", c.name, c.listen, got)
			continue
		}
		if got.IsValid() {
			t.Errorf("%s: a refused address was returned: %v", c.name, got)
		}
		if strings.ContainsAny(err.Error(), "\n\x1b") || len(err.Error()) > 400 {
			t.Errorf("%s: message %q", c.name, err)
		}
	}
	// What the command line gave is cut before it is quoted.
	_, err := ResolveListen(ctx, strings.Repeat("x", 5000)+":1", failing)
	if err == nil || len(err.Error()) > 400 {
		t.Fatalf("a long host: %v", err)
	}
}

// The listener is bound to the address that was checked, and reports the
// port the system chose.
func TestListen(t *testing.T) {
	addr, err := ResolveListen(context.Background(), DefaultListen, nil)
	if err != nil {
		t.Fatal(err)
	}
	l, bound, err := Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if bound.Addr() != loopback4 || bound.Port() == 0 || l.Addr().String() != bound.String() {
		t.Fatalf("bound %v, listener %v", bound, l.Addr())
	}
	// It answers on the loopback address.
	conn, err := net.Dial("tcp", bound.String())
	if err != nil {
		t.Fatalf("dial the bound address: %v", err)
	}
	conn.Close()

	// The address is checked again where it is bound: Listen takes no
	// address ResolveListen would not return.
	for _, a := range []string{"0.0.0.0:0", "[::]:0", "127.0.0.2:0", "192.168.1.1:0"} {
		if l, _, err := Listen(netip.MustParseAddrPort(a)); err == nil {
			l.Close()
			t.Errorf("Listen bound %s", a)
		}
	}
	// A port that is taken is an error, not another port.
	if l2, _, err := Listen(bound); err == nil {
		l2.Close()
		t.Fatal("a taken port was bound twice")
	}
}
