// Package mediaurl fixes media and stream URLs that only make sense on the machine
// that produced them: an MCP server (e.g. the DJI dock platform) often returns
// play URLs like http://127.0.0.1:8088/live/x.m3u8 because its streaming server runs
// beside it. Seen from anywhere else, 127.0.0.1 must become that machine's address.
package mediaurl

import (
	"encoding/json"
	"net"
	"net/url"
	"strings"
)

// IsLoopback reports whether host (no port) names the local machine.
func IsLoopback(host string) bool {
	h := strings.ToLower(strings.Trim(host, "[]"))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || h == "0.0.0.0" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

// ReplaceLoopback swaps a loopback host in raw for host, keeping scheme, port and path.
// URLs that are not loopback, and host itself being loopback or empty, leave raw unchanged.
func ReplaceLoopback(raw, host string) string {
	if host == "" || IsLoopback(host) || !strings.Contains(raw, "://") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || !IsLoopback(u.Hostname()) {
		return raw
	}
	if port := u.Port(); port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}
	return u.String()
}

// RewriteJSON applies ReplaceLoopback to every string in a JSON document.
// It returns the input unchanged if nothing needed replacing or it is not JSON.
func RewriteJSON(doc, host string) string {
	if host == "" || IsLoopback(host) {
		return doc
	}
	var v any
	if json.Unmarshal([]byte(doc), &v) != nil {
		return doc
	}
	changed := false
	var walk func(v any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case string:
			if r := ReplaceLoopback(x, host); r != x {
				changed = true
				return r
			}
		case []any:
			for i, e := range x {
				x[i] = walk(e)
			}
		case map[string]any:
			for k, e := range x {
				x[k] = walk(e)
			}
		}
		return v
	}
	v = walk(v)
	if !changed {
		return doc
	}
	b, err := json.Marshal(v)
	if err != nil {
		return doc
	}
	return string(b)
}
