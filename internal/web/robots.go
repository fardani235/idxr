package web

import (
	"bufio"
	"bytes"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// robotsAgent is the product token a robots.txt group names to address this
// tool.
const robotsAgent = "idxr"

// robots is what one host's robots.txt says to this tool.
type robots struct {
	// refused says why nothing may be fetched from the host in this run, or
	// "": a protected robots.txt is not permission, and one that fails is
	// not an answer.
	refused string
	rules   []robotsRule
	// delay is the Crawl-delay, or 0 when the file gives none.
	delay time.Duration
}

type robotsRule struct {
	allow   bool
	pattern string
}

// parseRobots reads a robots.txt. It takes the groups that name idxr when
// there is one, otherwise the groups for *, and keeps their Allow, Disallow,
// and Crawl-delay lines.
func parseRobots(data []byte) *robots {
	type group struct {
		agents    []string
		rules     []robotsRule
		delay     time.Duration
		truncated bool
	}
	var groups []*group
	var cur *group
	inAgents := false
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 4096), maxRobotsBytes+1)
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(key, "\ufeff")))
		value = strings.TrimSpace(value)
		switch key {
		case "user-agent":
			if !inAgents {
				cur = &group{}
				groups = append(groups, cur)
				inAgents = true
			}
			agent := strings.ToLower(value)
			if i := strings.IndexAny(agent, "/ \t"); i >= 0 {
				agent = agent[:i]
			}
			cur.agents = append(cur.agents, agent)
		case "allow", "disallow":
			inAgents = false
			if cur == nil || value == "" {
				// An empty Disallow allows everything, which is the default.
				continue
			}
			// The cap is per group. A file that names a large crawler
			// first must not spend the budget the group for this tool
			// needs: a group over the cap is refused rather than
			// silently allowed.
			if len(cur.rules) >= maxRobotsRules {
				cur.truncated = true
				continue
			}
			cur.rules = append(cur.rules, robotsRule{allow: key == "allow", pattern: value})
		case "crawl-delay":
			inAgents = false
			if cur == nil {
				continue
			}
			if s, err := strconv.ParseFloat(value, 64); err == nil && s > 0 {
				if s > MaxDelay.Seconds() {
					s = MaxDelay.Seconds()
				}
				cur.delay = time.Duration(s * float64(time.Second))
			}
		}
	}
	pick := func(name string) *robots {
		var out *robots
		for _, g := range groups {
			for _, a := range g.agents {
				if a != name {
					continue
				}
				if out == nil {
					out = &robots{}
				}
				out.rules = append(out.rules, g.rules...)
				if g.truncated {
					out.refused = fmt.Sprintf(
						"its robots.txt holds more than %d rules for this tool, so the host is skipped for this run",
						maxRobotsRules)
				}
				if g.delay > out.delay {
					out.delay = g.delay
				}
				break
			}
		}
		return out
	}
	if r := pick(robotsAgent); r != nil {
		return r
	}
	if r := pick("*"); r != nil {
		return r
	}
	return &robots{}
}

// allowed applies the longest matching Allow or Disallow to a URL. With no
// match, or with an Allow and a Disallow of one length, the URL is allowed.
func (r *robots) allowed(u *url.URL) bool {
	if r == nil {
		return true
	}
	target := u.EscapedPath()
	if target == "" {
		target = "/"
	}
	if u.RawQuery != "" {
		target += "?" + u.RawQuery
	}
	target = robotsForm(target)
	best, allow := -1, true
	for _, rule := range r.rules {
		pattern := robotsForm(rule.pattern)
		if !robotsMatch(pattern, target) {
			continue
		}
		n := len(pattern)
		if n > best || (n == best && rule.allow) {
			best, allow = n, rule.allow
		}
	}
	return allow
}

// robotsForm writes a path or a pattern in one form, so that a letter and
// its percent-encoding compare equal: an encoded letter, digit, hyphen,
// full stop, underscore, or tilde is decoded, and every other encoding is
// kept, in upper case.
func robotsForm(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	unhex := func(c byte) (byte, bool) {
		switch {
		case c >= '0' && c <= '9':
			return c - '0', true
		case c >= 'a' && c <= 'f':
			return c - 'a' + 10, true
		case c >= 'A' && c <= 'F':
			return c - 'A' + 10, true
		}
		return 0, false
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			hi, ok1 := unhex(s[i+1])
			lo, ok2 := unhex(s[i+2])
			if ok1 && ok2 {
				c := hi<<4 | lo
				if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.IndexByte("-._~", c) >= 0 {
					b.WriteByte(c)
				} else {
					b.WriteString(strings.ToUpper(s[i : i+3]))
				}
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// robotsMatch reports whether pattern matches the start of target. A * in
// the pattern matches any run of characters and a final $ matches the end.
// The match takes each literal piece at its first place after the last one,
// so its work is linear in the two lengths.
func robotsMatch(pattern, target string) bool {
	anchored := strings.HasSuffix(pattern, "$")
	if anchored {
		pattern = pattern[:len(pattern)-1]
	}
	pieces := strings.Split(pattern, "*")
	if !strings.HasPrefix(target, pieces[0]) {
		return false
	}
	pos := len(pieces[0])
	if len(pieces) == 1 {
		return !anchored || pos == len(target)
	}
	for i, piece := range pieces[1:] {
		last := i == len(pieces)-2
		if last && anchored {
			return len(target)-pos >= len(piece) && strings.HasSuffix(target, piece)
		}
		j := strings.Index(target[pos:], piece)
		if j < 0 {
			return false
		}
		pos += j + len(piece)
	}
	return true
}
