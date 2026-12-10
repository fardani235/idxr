package web

import (
	"net/netip"
	"net/url"
	"strings"
	"unicode/utf8"
)

// NormalizeURL checks a URL a person or a page gave and returns the form
// that is recorded and fetched: http or https, a lower-case host, no default
// port, no fragment, and a path. A URL with a user name or password is
// refused, because it would be stored and written in plain text.
func NormalizeURL(raw string) (string, error) {
	u, err := parseURL(raw)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func parseURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	switch {
	case raw == "":
		return nil, &URLError{"the URL is empty"}
	case len(raw) > MaxURLBytes:
		return nil, &URLError{"the URL is longer than 2048 bytes"}
	case !utf8.ValidString(raw):
		return nil, &URLError{"the URL is not valid UTF-8"}
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || r == ' ' || r == '\\' || droppedRune(r) {
			return nil, &URLError{"the URL holds a space, a backslash, or a control character"}
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, &URLError{"the URL cannot be read"}
	}
	return normalize(u)
}

// normalize is NormalizeURL for a parsed URL, such as a link resolved
// against its page. It returns a copy.
func normalize(in *url.URL) (*url.URL, error) {
	u := *in
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, &URLError{"the URL must start with http:// or https://"}
	}
	if u.Opaque != "" {
		return nil, &URLError{"the URL must start with http:// or https://"}
	}
	if u.User != nil {
		return nil, &URLError{"the URL holds a user name or password, which would be stored in plain text"}
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || strings.ContainsAny(host, " %\\") || strings.HasPrefix(host, ".") {
		return nil, &URLError{"the URL names no host"}
	}
	port := u.Port()
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		for _, c := range port {
			if c < '0' || c > '9' {
				return nil, &URLError{"the URL's port is not a number"}
			}
		}
		if len(port) > 5 {
			return nil, &URLError{"the URL's port is not a number"}
		}
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	u.Host = host
	if port != "" {
		u.Host += ":" + port
	}
	u.Fragment, u.RawFragment = "", ""
	if u.Path == "" {
		u.Path, u.RawPath = "/", ""
	}
	u.ForceQuery = false
	u.RawQuery = encodeUnsafe(u.RawQuery)
	s := u.String()
	for i := 0; i < len(s); i++ {
		if !urlByte(s[i]) {
			return nil, &URLError{"the URL holds a character that cannot be recorded"}
		}
	}
	if len(s) > MaxURLBytes {
		return nil, &URLError{"the URL is longer than 2048 bytes"}
	}
	// What is recorded must read back as itself.
	again, err := url.Parse(s)
	if err != nil || again.String() != s {
		return nil, &URLError{"the URL cannot be read"}
	}
	return again, nil
}

// urlByte reports a byte a recorded URL may hold: the unreserved and
// reserved characters of a URL and the percent sign.
func urlByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return strings.IndexByte("-._~:/?#[]@!$&'()*+,;=%", c) >= 0
}

// encodeUnsafe percent-encodes the bytes of a query that a URL may not
// hold as they are, such as a space or a quote in a link a page wrote.
func encodeUnsafe(q string) string {
	clean := true
	for i := 0; i < len(q); i++ {
		if !urlByte(q[i]) || q[i] == '#' {
			clean = false
			break
		}
	}
	if clean {
		return q
	}
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(q); i++ {
		c := q[i]
		if urlByte(c) && c != '#' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

// publicAddr reports whether a connection may be made to addr. A page is
// public, so the fetcher has no reason to reach this machine, the local
// network, or a cloud metadata service, and a redirect or a DNS answer that
// points there is refused where the connection is made.
func publicAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsUnspecified() || addr.IsLoopback() || addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() ||
		addr.IsInterfaceLocalMulticast() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}

// blocked are the ranges that are not public and that the netip predicates
// do not cover, and the ranges that carry an IPv4 address inside an IPv6 one,
// which could name a private IPv4 host.
var blocked = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8",       // this network
		"100.64.0.0/10",   // carrier-grade NAT
		"192.0.0.0/24",    // protocol assignments
		"192.0.2.0/24",    // documentation
		"192.88.99.0/24",  // 6to4 relay
		"198.18.0.0/15",   // benchmarking
		"198.51.100.0/24", // documentation
		"203.0.113.0/24",  // documentation
		"240.0.0.0/4",     // reserved, and broadcast
		"::/96",           // IPv4-compatible
		"::ffff:0:0:0/96", // IPv4-translated
		"64:ff9b::/96",    // NAT64
		"64:ff9b:1::/48",  // local NAT64
		"100::/64",        // discard
		"2001::/32",       // Teredo
		"2001:db8::/32",   // documentation
		"2002::/16",       // 6to4
		"fec0::/10",       // site-local
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// droppedRune reports a character that is never written: a control, a
// bidirectional override, or an invisible mark. It is the set
// safetext.Display drops.
func droppedRune(r rune) bool {
	switch {
	case r < 0x20, r == 0x7f:
		return true
	case r >= 0x80 && r <= 0x9f:
		return true
	case r >= 0x202a && r <= 0x202e:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	case r == 0x200e, r == 0x200f, r == 0x061c:
		return true
	case r == 0xfeff:
		return true
	case r >= 0xe0000 && r <= 0xe007f:
		return true
	case r == utf8.RuneError:
		return true
	}
	return false
}

// oneLine cleans text for a record or a report: control characters are
// dropped, white space becomes single spaces, and it is cut at max runes.
func oneLine(s string, max int) string {
	var b strings.Builder
	space, n := false, 0
	for _, r := range s {
		switch {
		case r == ' ' || r == '\n' || r == '\t' || r == '\r' || r == '\f' || r == '\v' || r == 0xa0 || r == 0x2028 || r == 0x2029:
			space = b.Len() > 0
			continue
		case droppedRune(r):
			continue
		}
		if space {
			if n+1 >= max {
				break
			}
			b.WriteByte(' ')
			n++
			space = false
		}
		if n >= max {
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}
