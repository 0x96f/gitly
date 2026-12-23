package auth

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/ssh"
)

const (
	argonTime    uint32 = 3
	argonMemory  uint32 = 64 * 1024 // 64 MiB
	argonThreads uint8  = 4
	argonKeyLen  uint32 = 32
	argonSaltLen        = 16
	tokenBytes          = 32
)

// HashPassword hashes a plaintext password using Argon2id with a random 16-byte salt
// and returns a PHC-formatted encoded hash string.
func HashPassword(password string) (string, error) {
	if password == "" {
		return "", errors.New("password cannot be empty")
	}
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	hash := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	encoded := fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		argonMemory,
		argonTime,
		argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	)
	return encoded, nil
}

// VerifyPassword checks whether password matches a PHC-encoded Argon2id hash
// using constant-time comparison.
func VerifyPassword(password, encoded string) bool {
	if password == "" || encoded == "" {
		return false
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false
	}

	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}

	var memory, iterations uint32
	var threads uint8
	for _, kv := range strings.Split(parts[3], ",") {
		pair := strings.SplitN(kv, "=", 2)
		if len(pair) != 2 {
			return false
		}
		v, err := strconv.ParseUint(pair[1], 10, 32)
		if err != nil {
			return false
		}
		switch pair[0] {
		case "m":
			memory = uint32(v)
		case "t":
			iterations = uint32(v)
		case "p":
			if v == 0 || v > 255 {
				return false
			}
			threads = uint8(v)
		default:
			return false
		}
	}
	if memory == 0 || iterations == 0 || threads == 0 {
		return false
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return false
	}
	expectedHash, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(expectedHash) == 0 {
		return false
	}

	computed := argon2.IDKey([]byte(password), salt, iterations, memory, threads, uint32(len(expectedHash)))
	return subtle.ConstantTimeCompare(expectedHash, computed) == 1
}

// GenerateToken generates a 32-byte cryptographically random token prefixed with prefix
// and returns both the plaintext token and its SHA-256 hex digest.
func GenerateToken(prefix string) (plaintext string, hash string, err error) {
	raw := make([]byte, tokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", "", fmt.Errorf("generate token: %w", err)
	}
	plaintext = prefix + base64.RawURLEncoding.EncodeToString(raw)
	hash = HashToken(plaintext)
	return plaintext, hash, nil
}

// HashToken returns the lowercase SHA-256 hex digest of plaintext.
func HashToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

var allowedSSHKeyTypes = map[string]bool{
	ssh.KeyAlgoED25519:      true,
	ssh.KeyAlgoECDSA256:     true,
	ssh.KeyAlgoECDSA384:     true,
	ssh.KeyAlgoECDSA521:     true,
	ssh.KeyAlgoRSA:          true,
	ssh.KeyAlgoSKED25519:    true,
	ssh.KeyAlgoSKECDSA256:   true,
}

// ParseAndFingerprintSSHKey parses a single OpenSSH authorized_keys line,
// rejects unsupported key types or trailing data, and returns the normalized
// authorized key string and SHA-256 fingerprint.
func ParseAndFingerprintSSHKey(pubKey string) (normalized string, fingerprint string, err error) {
	trimmed := strings.TrimSpace(pubKey)
	if trimmed == "" {
		return "", "", errors.New("public key is required")
	}
	if strings.ContainsAny(trimmed, "\r\n") {
		return "", "", errors.New("public key must be a single line")
	}

	pk, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(trimmed))
	if err != nil {
		return "", "", fmt.Errorf("invalid ssh public key: %w", err)
	}
	if len(bytes.TrimSpace(rest)) != 0 {
		return "", "", errors.New("unexpected trailing data in ssh public key")
	}
	if !allowedSSHKeyTypes[pk.Type()] {
		return "", "", fmt.Errorf("unsupported ssh key type %q", pk.Type())
	}

	normalized = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk)))
	fingerprint = ssh.FingerprintSHA256(pk)
	return normalized, fingerprint, nil
}

// CheckCSRF validates browser mutation requests by requiring X-Gitly-CSRF: 1
// and verifying that Origin or Referer (when present) matches allowedOrigin.
func CheckCSRF(r *http.Request, allowedOrigin string) bool {
	if r == nil {
		return false
	}
	if r.Header.Get("X-Gitly-CSRF") != "1" {
		return false
	}

	wantOrigin := canonicalOrigin(allowedOrigin)

	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		got := canonicalOrigin(origin)
		if got == "" {
			return false
		}
		if wantOrigin != "" && got != wantOrigin {
			return false
		}
		return true
	}

	if referer := strings.TrimSpace(r.Header.Get("Referer")); referer != "" {
		got := canonicalOrigin(referer)
		if got == "" {
			return false
		}
		if wantOrigin != "" && got != wantOrigin {
			return false
		}
		return true
	}

	return true
}

func canonicalOrigin(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Host)
	// Strip default ports for consistent comparison.
	if scheme == "http" && strings.HasSuffix(host, ":80") {
		host = strings.TrimSuffix(host, ":80")
	} else if scheme == "https" && strings.HasSuffix(host, ":443") {
		host = strings.TrimSuffix(host, ":443")
	}
	return scheme + "://" + host
}
