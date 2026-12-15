package mediaurl

import "testing"

func TestReplaceLoopback(t *testing.T) {
	cases := []struct{ in, host, want string }{
		{"http://127.0.0.1:8088/live/a_176-0-0.m3u8", "192.168.1.10", "http://192.168.1.10:8088/live/a_176-0-0.m3u8"},
		{"http://localhost/x.jpg?a=1&b=2", "dock.example.com", "http://dock.example.com/x.jpg?a=1&b=2"},
		{"webrtc://[::1]/live/a", "10.0.0.2", "webrtc://10.0.0.2/live/a"},
		{"http://192.168.1.5:8088/live/a.flv", "10.0.0.2", "http://192.168.1.5:8088/live/a.flv"},
		{"http://127.0.0.1:8088/live/a.flv", "127.0.0.1", "http://127.0.0.1:8088/live/a.flv"},
		{"http://127.0.0.1:8088/live/a.flv", "", "http://127.0.0.1:8088/live/a.flv"},
		{"not a url", "10.0.0.2", "not a url"},
	}
	for _, c := range cases {
		if got := ReplaceLoopback(c.in, c.host); got != c.want {
			t.Errorf("ReplaceLoopback(%q, %q) = %q, want %q", c.in, c.host, got, c.want)
		}
	}
	doc := `{"play_urls":{"hls":"http://127.0.0.1:8088/live/s.m3u8"},"sn":"127.0.0.1"}`
	got := RewriteJSON(doc, "192.168.1.10")
	if got != `{"play_urls":{"hls":"http://192.168.1.10:8088/live/s.m3u8"},"sn":"127.0.0.1"}` {
		t.Errorf("RewriteJSON = %s", got)
	}
	if RewriteJSON(`{"a":1}`, "h") != `{"a":1}` {
		t.Error("unchanged doc was re-encoded")
	}
}
