// Package auth implements device tokens (compatible with xiaozhi-esp32-server's
// HMAC-SHA256 "signature.timestamp" format) and manager console session tokens.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"strings"
	"time"
)

type Signer struct {
	secret []byte
	expire time.Duration
}

func NewSigner(secret string, expire time.Duration) *Signer {
	if expire <= 0 {
		expire = 30 * 24 * time.Hour
	}
	return &Signer{secret: []byte(secret), expire: expire}
}

func (s *Signer) sign(content string) string {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte(content))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// DeviceToken returns a token bound to clientID and deviceID.
func (s *Signer) DeviceToken(clientID, deviceID string) string {
	ts := time.Now().Unix()
	return s.sign(clientID+"|"+deviceID+"|"+strconv.FormatInt(ts, 10)) + "." + strconv.FormatInt(ts, 10)
}

func (s *Signer) VerifyDevice(token, clientID, deviceID string) bool {
	return s.verify(token, clientID+"|"+deviceID+"|")
}

// AdminToken returns a token for a manager console user.
func (s *Signer) AdminToken(user string) string {
	ts := time.Now().Unix()
	return base64.RawURLEncoding.EncodeToString([]byte(user)) + "." + s.sign("admin|"+user+"|"+strconv.FormatInt(ts, 10)) + "." + strconv.FormatInt(ts, 10)
}

// VerifyAdmin returns the user name of a valid admin token.
func (s *Signer) VerifyAdmin(token string) (string, bool) {
	userPart, rest, ok := strings.Cut(token, ".")
	if !ok {
		return "", false
	}
	u, err := base64.RawURLEncoding.DecodeString(userPart)
	if err != nil {
		return "", false
	}
	return string(u), s.verify(rest, "admin|"+string(u)+"|")
}

func (s *Signer) verify(token, prefix string) bool {
	sig, tsStr, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil || time.Since(time.Unix(ts, 0)) > s.expire {
		return false
	}
	return hmac.Equal([]byte(sig), []byte(s.sign(prefix+tsStr)))
}
