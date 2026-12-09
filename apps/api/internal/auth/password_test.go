package auth

import (
	"strings"
	"testing"

	"matchpoint/apps/api/internal/httpx"
)

func TestPasswordHashRoundTrip(t *testing.T) {
	hash, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("unexpected parameters: %s", hash)
	}
	if strings.Contains(hash, "correct") {
		t.Fatal("the password appears in the hash")
	}
	if ok, err := VerifyPassword("correct horse battery", hash); err != nil || !ok {
		t.Fatalf("right password refused: %v %v", ok, err)
	}
	if ok, err := VerifyPassword("Correct horse battery", hash); err != nil || ok {
		t.Fatalf("wrong password accepted: %v %v", ok, err)
	}
	again, _ := HashPassword("correct horse battery")
	if again == hash {
		t.Fatal("two hashes of one password must differ (salt)")
	}
}

func TestMalformedHashesAreErrors(t *testing.T) {
	for _, bad := range []string{"", "plaintext", "$argon2i$v=19$m=1,t=1,p=1$a$b", "$argon2id$v=1$m=19456,t=2,p=1$c2FsdA$a2V5",
		"$argon2id$v=19$nonsense$c2FsdA$a2V5", "$argon2id$v=19$m=19456,t=2,p=1$!!$a2V5", "$argon2id$v=19$m=19456,t=2,p=1$c2FsdA$"} {
		if ok, err := VerifyPassword("x", bad); ok || err == nil {
			t.Errorf("%q: ok=%v err=%v", bad, ok, err)
		}
	}
}

func TestInputRules(t *testing.T) {
	for _, bad := range []string{"", "nope", "a@", "Name <a@b.test>", "a b@c.test", strings.Repeat("a", 260) + "@x.test"} {
		if _, err := validateEmail(bad); err == nil {
			t.Errorf("email %q accepted", bad)
		}
	}
	if got, err := validateEmail("  Ada@Example.TEST "); err != nil || got != "ada@example.test" {
		t.Fatalf("got %q %v", got, err)
	}
	for _, bad := range []string{"", "short", "123456789", strings.Repeat("x", 129)} {
		if err := validatePassword(bad); err == nil {
			t.Errorf("password of length %d accepted", len(bad))
		}
	}
	if err := validatePassword("ten chars!"); err != nil {
		t.Fatal(err)
	}
	if _, known := httpx.AsError(validatePassword("")); !known {
		t.Fatal("validation errors must be client errors")
	}
}
