package auth

import "testing"

func TestDeviceToken(t *testing.T) {
	s := NewSigner("secret", 0)
	tok := s.DeviceToken("c1", "aa:bb")
	if !s.VerifyDevice(tok, "c1", "aa:bb") {
		t.Fatal("valid token rejected")
	}
	if s.VerifyDevice(tok, "c2", "aa:bb") || NewSigner("other", 0).VerifyDevice(tok, "c1", "aa:bb") {
		t.Fatal("invalid token accepted")
	}
}

func TestAdminToken(t *testing.T) {
	s := NewSigner("secret", 0)
	u, ok := s.VerifyAdmin(s.AdminToken("admin"))
	if !ok || u != "admin" {
		t.Fatal("admin token rejected")
	}
	if _, ok := s.VerifyAdmin("x.y.z"); ok {
		t.Fatal("garbage accepted")
	}
}
