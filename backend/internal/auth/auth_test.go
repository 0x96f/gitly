package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestPasswordHashAndVerify(t *testing.T) {
	hash, err := HashPassword("correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$") {
		t.Fatalf("unexpected hash format: %q", hash)
	}
	if !VerifyPassword("correct-horse-battery-staple", hash) {
		t.Fatalf("VerifyPassword() returned false for valid password")
	}
	if VerifyPassword("wrong-password", hash) {
		t.Fatalf("VerifyPassword() returned true for wrong password")
	}
	if VerifyPassword("anything", "not-a-valid-hash") {
		t.Fatalf("VerifyPassword() returned true for malformed hash")
	}
	if _, err := HashPassword(""); err == nil {
		t.Fatalf("HashPassword(\"\") expected error")
	}

	// Random salt guarantees distinct hashes for identical passwords.
	hash2, err := HashPassword("correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("second HashPassword() error = %v", err)
	}
	if hash == hash2 {
		t.Fatalf("expected distinct salted hashes")
	}
}

func TestGenerateAndHashToken(t *testing.T) {
	tok, hash, err := GenerateToken("glt_")
	if err != nil {
		t.Fatalf("GenerateToken() error = %v", err)
	}
	if !strings.HasPrefix(tok, "glt_") {
		t.Fatalf("token %q missing prefix", tok)
	}
	if len(hash) != 64 {
		t.Fatalf("hash length = %d, want 64", len(hash))
	}
	if got := HashToken(tok); got != hash {
		t.Fatalf("HashToken() = %q, want %q", got, hash)
	}
}

func TestParseAndFingerprintSSHKey(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("NewPublicKey() error = %v", err)
	}
	authorized := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " alice@laptop\n"

	norm, fp, err := ParseAndFingerprintSSHKey(authorized)
	if err != nil {
		t.Fatalf("ParseAndFingerprintSSHKey() error = %v", err)
	}
	if !strings.HasPrefix(norm, "ssh-ed25519 ") {
		t.Fatalf("unexpected normalized key: %q", norm)
	}
	if strings.Contains(norm, "alice@laptop") {
		t.Fatalf("normalized key should strip comment: %q", norm)
	}
	if !strings.HasPrefix(fp, "SHA256:") {
		t.Fatalf("unexpected fingerprint: %q", fp)
	}

	// Reject multi-line input.
	if _, _, err := ParseAndFingerprintSSHKey(norm + "\n" + norm); err == nil {
		t.Fatalf("expected error for multi-line ssh key")
	}
	// Reject invalid input.
	if _, _, err := ParseAndFingerprintSSHKey("ssh-ed25519 notbase64"); err == nil {
		t.Fatalf("expected error for invalid ssh key")
	}
}

func TestValidateUsernameAndRepoName(t *testing.T) {
	validUsers := []string{"alice", "bob-1", "carol_dev", "dan.smith", "a"}
	for _, u := range validUsers {
		if err := ValidateUsername(u); err != nil {
			t.Errorf("ValidateUsername(%q) unexpected error: %v", u, err)
		}
	}

	invalidUsers := []string{
		"", "Alice", ".", "..", "a..b", "foo.git", "-bob", ".bob", "_server",
		"api", "login", "setup", "forgot-password", "admin", "settings", "new", "assets",
		"two-factor-setup",
		"has space", "a/b", strings.Repeat("a", 40),
	}
	for _, u := range invalidUsers {
		if err := ValidateUsername(u); err == nil {
			t.Errorf("ValidateUsername(%q) expected error, got nil", u)
		}
	}

	validRepos := []string{"gitly", "my-repo_1.0", ".github", "a"}
	for _, r := range validRepos {
		if err := ValidateRepoName(r); err != nil {
			t.Errorf("ValidateRepoName(%q) unexpected error: %v", r, err)
		}
	}

	invalidRepos := []string{
		"", "MyRepo", ".", "..", "a..b", "repo.git", "-flag", "_server", "a/b",
		strings.Repeat("r", 101),
	}
	for _, r := range invalidRepos {
		if err := ValidateRepoName(r); err == nil {
			t.Errorf("ValidateRepoName(%q) expected error, got nil", r)
		}
	}
}

func TestRateLimiter(t *testing.T) {
	rl := NewRateLimiter(3, 10*time.Second)
	base := time.Unix(1000, 0)

	if !rl.AllowAt("ip1", base) || !rl.AllowAt("ip1", base.Add(time.Second)) || !rl.AllowAt("ip1", base.Add(2*time.Second)) {
		t.Fatalf("first 3 requests should be allowed")
	}
	if rl.AllowAt("ip1", base.Add(3*time.Second)) {
		t.Fatalf("4th request within window should be rejected")
	}
	// Separate key unaffected.
	if !rl.AllowAt("ip2", base.Add(3*time.Second)) {
		t.Fatalf("separate key should be allowed")
	}
	// After window passes oldest entry, allowed again.
	if !rl.AllowAt("ip1", base.Add(11*time.Second)) {
		t.Fatalf("request after sliding window should be allowed")
	}
}

func TestCheckCSRF(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "http://localhost:8080/api/v1/repos", nil)
	if CheckCSRF(req, "http://localhost:3000") {
		t.Fatalf("missing X-Gitly-CSRF should fail")
	}

	req.Header.Set("X-Gitly-CSRF", "1")
	req.Header.Set("Origin", "http://localhost:3000")
	if !CheckCSRF(req, "http://localhost:3000") {
		t.Fatalf("matching Origin should pass")
	}

	req.Header.Set("Origin", "https://evil.example.com")
	if CheckCSRF(req, "http://localhost:3000") {
		t.Fatalf("mismatched Origin should fail")
	}

	req.Header.Del("Origin")
	req.Header.Set("Referer", "http://localhost:3000/alice/demo")
	if !CheckCSRF(req, "http://localhost:3000") {
		t.Fatalf("matching Referer should pass")
	}

	req.Header.Set("Referer", "http://evil.example.com/page")
	if CheckCSRF(req, "http://localhost:3000") {
		t.Fatalf("mismatched Referer should fail")
	}

	// No Origin/Referer with valid custom header passes (e.g. non-browser/same-site fetch).
	req.Header.Del("Referer")
	if !CheckCSRF(req, "http://localhost:3000") {
		t.Fatalf("custom header without Origin/Referer should pass")
	}
}
