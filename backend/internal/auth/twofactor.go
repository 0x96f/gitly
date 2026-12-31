package auth

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"fmt"
	"image/png"
	"math/big"
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

// TOTP settings. These match what authenticator apps assume by default.
const (
	totpPeriod = 30
	totpDigits = otp.DigitsSix
	totpSkew   = 1 // accept one step before and after now, for clock drift
)

// GenerateTOTPKey creates a new random TOTP secret for account.
func GenerateTOTPKey(issuer, account string) (*otp.Key, error) {
	// A colon in the issuer would be read as the issuer/account separator in
	// the otpauth label, so turn it into a space.
	issuer = strings.Join(strings.Fields(strings.ReplaceAll(issuer, ":", " ")), " ")
	return totp.Generate(totp.GenerateOpts{
		Issuer:      issuer,
		AccountName: account,
		Period:      totpPeriod,
		SecretSize:  20,
		Digits:      totpDigits,
		Algorithm:   otp.AlgorithmSHA1,
	})
}

// TOTPQRCodeDataURI renders key as a QR code PNG data URI for the setup page.
func TOTPQRCodeDataURI(key *otp.Key) (string, error) {
	img, err := key.Image(240, 240)
	if err != nil {
		return "", fmt.Errorf("render qr code: %w", err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", fmt.Errorf("encode qr code: %w", err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// VerifyTOTP checks code against secret at now, allowing totpSkew steps of
// drift. On a match it returns the time step the code belongs to, so the
// caller can reject a second use of the same step.
func VerifyTOTP(secret, code string, now time.Time) (step int64, ok bool) {
	code = strings.TrimSpace(code)
	if len(code) != totpDigits.Length() {
		return 0, false
	}
	opts := totp.ValidateOpts{Period: totpPeriod, Digits: totpDigits, Algorithm: otp.AlgorithmSHA1}
	current := now.Unix() / totpPeriod
	matched := int64(-1)
	// Check every step in the window without stopping early, so timing does
	// not show which step matched.
	for d := int64(-totpSkew); d <= totpSkew; d++ {
		s := current + d
		want, err := totp.GenerateCodeCustom(secret, time.Unix(s*totpPeriod, 0), opts)
		if err != nil {
			return 0, false
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 && matched < 0 {
			matched = s
		}
	}
	if matched < 0 {
		return 0, false
	}
	return matched, true
}

// GenerateEmailCode returns a random 6-digit code.
func GenerateEmailCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", fmt.Errorf("generate code: %w", err)
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// HashChallengeCode hashes an email code bound to its challenge, so a code
// from one challenge never matches another.
func HashChallengeCode(challengeTokenHash, code string) string {
	return HashToken(challengeTokenHash + ":" + strings.TrimSpace(code))
}

// CodesEqual compares two hashes in constant time.
func CodesEqual(a, b string) bool {
	return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

var recoveryEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// GenerateRecoveryCodes returns n codes shaped like "abcd-efgh-ijkl-mnop"
// (80 random bits each) and their hashes for storage.
func GenerateRecoveryCodes(n int) (codes []string, hashes []string, err error) {
	for range n {
		b := make([]byte, 10)
		if _, err := rand.Read(b); err != nil {
			return nil, nil, fmt.Errorf("generate recovery code: %w", err)
		}
		s := strings.ToLower(recoveryEncoding.EncodeToString(b))
		code := s[0:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16]
		codes = append(codes, code)
		hashes = append(hashes, HashRecoveryCode(code))
	}
	return codes, hashes, nil
}

// HashRecoveryCode normalizes a recovery code (case, spaces, dashes) and
// hashes it.
func HashRecoveryCode(code string) string {
	norm := strings.ToLower(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(code)))
	return HashToken("recovery:" + norm)
}

// MinSecretKeyLength is the shortest accepted GITLY_SECRET_KEY.
const MinSecretKeyLength = 32

// ErrSecretKeyTooShort means GITLY_SECRET_KEY is set but too short.
var ErrSecretKeyTooShort = fmt.Errorf("secret key must be at least %d characters", MinSecretKeyLength)

// SecretBox encrypts small secrets, such as TOTP secrets, with AES-256-GCM.
// The key is the SHA-256 of the configured secret key.
type SecretBox struct {
	aead cipher.AEAD
}

// NewSecretBox builds a SecretBox from the configured secret key.
func NewSecretBox(secretKey string) (*SecretBox, error) {
	if len(secretKey) < MinSecretKeyLength {
		return nil, ErrSecretKeyTooShort
	}
	key := sha256.Sum256([]byte(secretKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &SecretBox{aead: aead}, nil
}

// Seal encrypts plaintext. context is authenticated but not stored, for
// example "totp:42", so a ciphertext copied to another user's row does not
// open.
func (b *SecretBox) Seal(plaintext []byte, context string) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return b.aead.Seal(nonce, nonce, plaintext, []byte(context)), nil
}

// TOTPContext is the SecretBox context of a user's TOTP secret. It binds the
// ciphertext to its user, so a ciphertext copied to another user's row does
// not decrypt.
func TOTPContext(userID int64) string {
	return fmt.Sprintf("totp:%d", userID)
}

// ErrDecrypt means a ciphertext was damaged, made with another key, or made
// for another context.
var ErrDecrypt = errors.New("cannot decrypt secret")

// Open decrypts a ciphertext from Seal with the same context.
func (b *SecretBox) Open(ciphertext []byte, context string) ([]byte, error) {
	ns := b.aead.NonceSize()
	if len(ciphertext) < ns+b.aead.Overhead() {
		return nil, ErrDecrypt
	}
	pt, err := b.aead.Open(nil, ciphertext[:ns], ciphertext[ns:], []byte(context))
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
}
