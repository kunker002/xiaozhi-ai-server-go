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

func TestUserToken(t *testing.T) {
	s := NewSigner("secret", 0)
	tok := s.UserToken(42)
	if id, ok := s.VerifyUser(tok); !ok || id != 42 {
		t.Fatal("user token rejected")
	}
	if _, ok := s.VerifyAdmin(tok); ok {
		t.Fatal("user token accepted as admin token")
	}
	if _, ok := s.VerifyUser(s.AdminToken("admin")); ok {
		t.Fatal("admin token accepted as user token")
	}
	if _, ok := s.VerifyUser("43" + tok[2:]); ok {
		t.Fatal("tampered user id accepted")
	}
}

func TestPassword(t *testing.T) {
	h, err := HashPassword("p@ss")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(h, "p@ss") || CheckPassword(h, "pass") || CheckPassword("", "") {
		t.Fatal("password check wrong")
	}
}
