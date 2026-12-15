package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/mediaurl"
)

// Media proxy: tool cards often link to http:// photos, videos and live streams (a
// drone dock's OSS or SRS on the LAN). A page served over https may not load them,
// and a phone may not reach the LAN, so the browser can load them through this server.
//
// The browser first asks to sign the URLs it wants (POST /api/user/media-sign or
// /api/media-sign). Only URLs that appear in a tool card of that user's history (or,
// for the admin console, of any history) are signed, so this is not an open proxy.
// The signed link (GET /api/media-proxy?u=&e=&s=) needs no Authorization header, so it
// works in <img> and <video>. HLS playlists are rewritten so their segments go through
// the proxy too.

const mediaSigTTL = 24 * time.Hour

// maxPlaylist caps an HLS playlist read into memory for rewriting.
const maxPlaylist = 2 << 20

var mediaClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   16,
	},
}

func (s *Server) signMedia(u string) string {
	exp := time.Now().Add(mediaSigTTL).Unix()
	q := url.Values{}
	q.Set("u", u)
	q.Set("e", strconv.FormatInt(exp, 10))
	q.Set("s", s.admin.MediaSig(u, exp))
	return "/api/media-proxy?" + q.Encode()
}

// cardURLs collects every string in the tool cards of a device's history ("" = all devices).
func (s *Server) cardURLs(deviceID string) (map[string]bool, error) {
	msgs, err := s.store.ListMessages(deviceID, 0, 500)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			if strings.HasPrefix(x, "http://") || strings.HasPrefix(x, "https://") {
				out[x] = true
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	for _, m := range msgs {
		if m.Role != "card" {
			continue
		}
		var v any
		if json.Unmarshal([]byte(m.Content), &v) == nil {
			walk(v)
		}
	}
	return out, nil
}

func (s *Server) mediaSign(w http.ResponseWriter, r *http.Request, deviceID string) {
	var in struct {
		URLs []string `json:"urls"`
	}
	if !decode(w, r, &in) {
		return
	}
	known, err := s.cardURLs(deviceID)
	if err != nil {
		storeErr(w, err)
		return
	}
	out := map[string]string{}
	for _, u := range in.URLs {
		if known[u] && strings.HasPrefix(u, "http://") {
			out[u] = s.signMedia(u)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"urls": out})
}

func (s *Server) handleMediaSign(w http.ResponseWriter, r *http.Request) { s.mediaSign(w, r, "") }

func (s *Server) handleUserMediaSign(w http.ResponseWriter, r *http.Request) {
	s.mediaSign(w, r, ctxUser(r).DeviceID())
}

var passHeaders = []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified", "Cache-Control", "Expires"}

func (s *Server) handleMediaProxy(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	u := q.Get("u")
	exp, _ := strconv.ParseInt(q.Get("e"), 10, 64)
	if u == "" || !s.admin.VerifyMediaSig(u, exp, q.Get("s")) {
		writeErr(w, http.StatusForbidden, "invalid or expired media link")
		return
	}
	target, err := url.Parse(u)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") {
		writeErr(w, http.StatusBadRequest, "bad url")
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, u, nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// A playlist is rewritten whole, so never ask the origin for part of it
	// (native HLS players send Range) or for a 304.
	playlistPath := strings.HasSuffix(strings.ToLower(target.Path), ".m3u8")
	for _, h := range []string{"Range", "If-None-Match", "If-Modified-Since", "If-Range", "Accept"} {
		if playlistPath && h != "Accept" {
			continue
		}
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	resp, err := mediaClient.Do(req)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()

	if isPlaylist(resp, target) && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent) {
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxPlaylist))
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		out := s.rewritePlaylist(body, resp.Request.URL)
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Length", strconv.Itoa(len(out)))
		w.WriteHeader(http.StatusOK)
		w.Write(out)
		return
	}

	for _, h := range passHeaders {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method == http.MethodHead {
		return
	}
	// Flush as data arrives so a live FLV stream plays without delay.
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

func isPlaylist(resp *http.Response, u *url.URL) bool {
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	return strings.Contains(ct, "mpegurl") || strings.HasSuffix(strings.ToLower(u.Path), ".m3u8")
}

var uriAttr = regexp.MustCompile(`URI="([^"]+)"`)

// rewritePlaylist points every URI of an HLS playlist (segments, sub-playlists, keys,
// init segments) at the proxy, resolved against the playlist's own URL.
func (s *Server) rewritePlaylist(body []byte, base *url.URL) []byte {
	proxied := func(ref string) string {
		u, err := base.Parse(strings.TrimSpace(ref))
		if err != nil {
			return ref
		}
		// A segment on 127.0.0.1 lives on the playlist's own server.
		return s.signMedia(mediaurl.ReplaceLoopback(u.String(), base.Hostname()))
	}
	var out bytes.Buffer
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 64<<10), maxPlaylist)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.TrimSpace(line) == "":
		case strings.HasPrefix(line, "#"):
			line = uriAttr.ReplaceAllStringFunc(line, func(m string) string {
				return fmt.Sprintf(`URI="%s"`, proxied(uriAttr.FindStringSubmatch(m)[1]))
			})
		default:
			line = proxied(line)
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return out.Bytes()
}
