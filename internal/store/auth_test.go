package store

import "testing"

func TestPasswordHashCheck(t *testing.T) {
	hash, err := HashPassword("mera-password-123")
	if err != nil {
		t.Fatalf("hash nahi bana: %v", err)
	}
	if hash == "mera-password-123" {
		t.Fatal("hash asal password jaisa nahi hona chahiye")
	}
	if !CheckPassword(hash, "mera-password-123") {
		t.Fatal("sahi password pass hona chahiye tha")
	}
	if CheckPassword(hash, "galat-password") {
		t.Fatal("galat password pass ho gaya")
	}
	if CheckPassword("", "kuch-bhi") {
		t.Fatal("khali hash par pass nahi hona chahiye")
	}
}

func TestNormalizeEmail(t *testing.T) {
	if got := NormalizeEmail("  Dukaan@Example.COM "); got != "dukaan@example.com" {
		t.Fatalf("email ek roop me nahi aaya: %q", got)
	}
}
