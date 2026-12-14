// Package auth implements device tokens (compatible with xiaozhi-esp32-server's
// HMAC-SHA256 "signature.timestamp" format) and manager console session tokens.
package auth

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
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

// UserToken returns a token for an app user (phone voice chat). It is signed
// with a different prefix so it can never pass as an admin token.
func (s *Signer) UserToken(userID int64) string {
	ts := time.Now().Unix()
	id := strconv.FormatInt(userID, 10)
	return id + "." + s.sign("user|"+id+"|"+strconv.FormatInt(ts, 10)) + "." + strconv.FormatInt(ts, 10)
}

// VerifyUser returns the user id of a valid user token.
func (s *Signer) VerifyUser(token string) (int64, bool) {
	idPart, rest, ok := strings.Cut(token, ".")
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(idPart, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, s.verify(rest, "user|"+idPart+"|")
}

// HashPassword derives a salted PBKDF2-SHA256 hash: "pbkdf2$<iter>$<salt>$<hash>".
func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, pbkdf2Iter, 32)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return "pbkdf2$" + strconv.Itoa(pbkdf2Iter) + "$" + enc.EncodeToString(salt) + "$" + enc.EncodeToString(key), nil
}

const pbkdf2Iter = 120000

// CheckPassword reports whether password matches a hash from HashPassword.
func CheckPassword(hash, password string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2" {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter <= 0 {
		return false
	}
	enc := base64.RawStdEncoding
	salt, err1 := enc.DecodeString(parts[2])
	want, err2 := enc.DecodeString(parts[3])
	if err1 != nil || err2 != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iter, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

// MediaSig signs a media proxy URL so a browser can load it in <img> / <video>,
// which cannot send an Authorization header.
func (s *Signer) MediaSig(url string, exp int64) string {
	return s.sign(fmt.Sprintf("media|%d|%s", exp, url))
}

// VerifyMediaSig checks a signature made by MediaSig and that it has not expired.
func (s *Signer) VerifyMediaSig(url string, exp int64, sig string) bool {
	if time.Now().Unix() > exp {
		return false
	}
	return hmac.Equal([]byte(sig), []byte(s.MediaSig(url, exp)))
}
