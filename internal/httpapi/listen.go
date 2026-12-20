// Package httpapi is the loopback HTTP transport of the local API. It owns
// what is about HTTP and nothing else: the address the server may listen on,
// the token file, the Host and bearer checks, reading a body, writing a
// document or a stream of events, and the access log. Every operation is a
// call into internal/api.
package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"time"
)

// DefaultListen is the address the server listens on when none is given:
// the IPv4 loopback address and a port the operating system chooses.
const DefaultListen = "127.0.0.1:0"

// The two addresses the server may listen on. Another loopback address,
// such as 127.0.0.2, is not one of them: the Host check names these two and
// "localhost", and nothing else reaches the server.
var (
	loopback4 = netip.MustParseAddr("127.0.0.1")
	loopback6 = netip.IPv6Loopback()
)

func accepted(a netip.Addr) bool {
	// An IPv4 address written in IPv6 form is compared as the IPv4 address
	// it is; an address with a zone is not a loopback literal.
	if a.Zone() != "" {
		return false
	}
	a = a.Unmap()
	return a == loopback4 || a == loopback6
}

// Lookup resolves a host name to its addresses. The zero value of a caller's
// field means the system resolver.
type Lookup func(ctx context.Context, host string) ([]netip.Addr, error)

func systemLookup(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// lookupTimeout bounds resolving the host name of --listen.
const lookupTimeout = 5 * time.Second

// ResolveListen checks the value of --listen and returns the address to
// bind. The host must be 127.0.0.1, [::1], or a name whose every address is
// one of those two; the port must be a number from 0 to 65535, where 0 lets
// the operating system choose. Everything else is refused: an empty host,
// 0.0.0.0, [::], another loopback address, a public address, and a name
// that resolves to any other address or to none.
//
// The result is always an address, never the name: the name is resolved
// once, here, so what was checked is what is bound.
func ResolveListen(ctx context.Context, listen string, lookup Lookup) (netip.AddrPort, error) {
	host, portText, err := net.SplitHostPort(listen)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("the address %s is not a host and a port, as in 127.0.0.1:0", strconv.Quote(short(listen)))
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || portText == "" || portText[0] == '+' {
		return netip.AddrPort{}, fmt.Errorf("the port %s is not a number from 0 to 65535", strconv.Quote(short(portText)))
	}
	if host == "" {
		return netip.AddrPort{}, errors.New("the address names no host, which would listen on every interface; give 127.0.0.1 or [::1]")
	}
	refused := func(what string) error {
		return fmt.Errorf("%s is not a loopback address this server listens on; give 127.0.0.1, [::1], or a name that resolves only to them", what)
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if !accepted(addr) {
			return netip.AddrPort{}, refused("the address " + addr.String())
		}
		return netip.AddrPortFrom(addr.Unmap(), uint16(port)), nil
	}
	if lookup == nil {
		lookup = systemLookup
	}
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	addrs, err := lookup(ctx, host)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("the host %s cannot be resolved", strconv.Quote(short(host)))
	}
	if len(addrs) == 0 {
		return netip.AddrPort{}, fmt.Errorf("the host %s has no address", strconv.Quote(short(host)))
	}
	chosen := netip.Addr{}
	for _, a := range addrs {
		if !accepted(a) {
			return netip.AddrPort{}, refused("the host " + strconv.Quote(short(host)) + ", which resolves to " + a.String() + ",")
		}
		// The IPv4 address is preferred when the name has both.
		if a = a.Unmap(); !chosen.IsValid() || a == loopback4 {
			chosen = a
		}
	}
	return netip.AddrPortFrom(chosen, uint16(port)), nil
}

// Listen binds addr, which ResolveListen returned, and reports the address
// that was bound, with the port the operating system chose for port 0. The
// bound address is checked again: a listener on anything but the two
// loopback addresses is closed and refused.
func Listen(addr netip.AddrPort) (net.Listener, netip.AddrPort, error) {
	if !accepted(addr.Addr()) {
		return nil, netip.AddrPort{}, errors.New("the address is not a loopback address this server listens on")
	}
	network := "tcp4"
	if addr.Addr().Is6() {
		network = "tcp6"
	}
	l, err := net.Listen(network, addr.String())
	if err != nil {
		return nil, netip.AddrPort{}, err
	}
	tcp, ok := l.Addr().(*net.TCPAddr)
	if !ok {
		l.Close()
		return nil, netip.AddrPort{}, errors.New("the listener has no TCP address")
	}
	bound := tcp.AddrPort()
	bound = netip.AddrPortFrom(bound.Addr().Unmap(), bound.Port())
	if !accepted(bound.Addr()) {
		l.Close()
		return nil, netip.AddrPort{}, errors.New("the listener was not bound to a loopback address")
	}
	return l, bound, nil
}

// short is a value from the command line cut to a length a message can
// carry. It is quoted by the caller.
func short(s string) string {
	if len(s) > 80 {
		return s[:80]
	}
	return s
}
