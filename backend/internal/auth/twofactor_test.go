package auth

import (
	"bytes"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

// RFC 6238 SHA-1 test secret ("12345678901234567890") in base32.
const rfcSecret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

func TestVerifyTOTPRFCVectors(t *testing.T) {
	cases := []struct {
		unix int64
		code string
		step int64
	}{
		{59, "287082", 1},
		{1111111109, "081804", 37037036},
	}
	for _, c := range cases {
		step, ok := VerifyTOTP(rfcSecret, c.code, time.Unix(c.unix, 0))
		if !ok || step != c.step {
			t.Fatalf("T=%d: got step=%d ok=%v, want step=%d ok=true", c.unix, step, ok, c.step)
		}
	}
}

func TestVerifyTOTPWindow(t *testing.T) {
	// Code for step 1000 (T = 30000).
	code, err := totp.GenerateCode(rfcSecret, time.Unix(1000*30, 0))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		offset int64 // steps between now and the code's step
		ok     bool
	}{
		{"current", 0, true},
		{"one step ahead of code", 1, true},
		{"one step behind code", -1, true},
		{"two steps ahead of code", 2, false},
		{"two steps behind code", -2, false},
	}
	for _, c := range cases {
		now := time.Unix((1000+c.offset)*30+5, 0)
		step, ok := VerifyTOTP(rfcSecret, code, now)
		if ok != c.ok {
			t.Fatalf("%s: ok=%v want %v", c.name, ok, c.ok)
		}
		if ok && step != 1000 {
			t.Fatalf("%s: step=%d want 1000", c.name, step)
		}
		if !ok && step != 0 {
			t.Fatalf("%s: step=%d on failure, want 0", c.name, step)
		}
	}
}

func TestVerifyTOTPRejectsMalformed(t *testing.T) {
	now := time.Unix(59, 0)
	for _, code := range []string{"", "28708", "2870822", "abcdef", "28 082", "28708a", "２８７０８２", "-28708"} {
		if _, ok := VerifyTOTP(rfcSecret, code, now); ok {
			t.Fatalf("code %q accepted", code)
		}
	}
	// Surrounding whitespace is trimmed.
	if _, ok := VerifyTOTP(rfcSecret, " 287082\n", now); !ok {
		t.Fatal("trimmed code rejected")
	}
	// Wrong secret and invalid base32 secret.
	if _, ok := VerifyTOTP("MFRGGZDFMFRGGZDFMFRGGZDFMFRGGZDF", "287082", now); ok {
		t.Fatal("wrong secret accepted")
	}
	if _, ok := VerifyTOTP("!!!not-base32!!!", "287082", now); ok {
		t.Fatal("invalid secret accepted")
	}
}

func TestGenerateTOTPKeyUsable(t *testing.T) {
	key, err := GenerateTOTPKey("Gitly", "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if key.Issuer() != "Gitly" || key.AccountName() != "alice@example.com" {
		t.Fatalf("unexpected key %s", key.URL())
	}
	other, _ := GenerateTOTPKey("Gitly", "alice@example.com")
	if key.Secret() == other.Secret() {
		t.Fatal("two keys share a secret")
	}
	now := time.Now()
	code, err := totp.GenerateCode(key.Secret(), now)
	if err != nil {
		t.Fatal(err)
	}
	step, ok := VerifyTOTP(key.Secret(), code, now)
	if !ok || step != now.Unix()/30 {
		t.Fatalf("generated code rejected: step=%d ok=%v", step, ok)
	}
}

func TestTOTPQRCodeDataURI(t *testing.T) {
	key, err := GenerateTOTPKey("Gitly", "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	uri, err := TOTPQRCodeDataURI(key)
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(uri, prefix) || len(uri) <= len(prefix)+100 {
		t.Fatalf("bad data URI: %.40s", uri)
	}
}

func TestGenerateEmailCodeFormat(t *testing.T) {
	re := regexp.MustCompile(`^[0-9]{6}$`)
	seen := map[string]bool{}
	for range 50 {
		code, err := GenerateEmailCode()
		if err != nil {
			t.Fatal(err)
		}
		if !re.MatchString(code) {
			t.Fatalf("bad code %q", code)
		}
		seen[code] = true
	}
	if len(seen) < 2 {
		t.Fatal("codes are not random")
	}
}

func TestHashChallengeCodeBoundToChallenge(t *testing.T) {
	a := HashChallengeCode("challenge-a", "123456")
	b := HashChallengeCode("challenge-b", "123456")
	if a == b {
		t.Fatal("same code hashes equal across challenges")
	}
	if a != HashChallengeCode("challenge-a", " 123456 ") {
		t.Fatal("whitespace should be trimmed")
	}
	if a == HashChallengeCode("challenge-a", "123457") {
		t.Fatal("different codes hash equal")
	}
}

func TestCodesEqual(t *testing.T) {
	if CodesEqual("", "") {
		t.Fatal("empty hashes must not be equal")
	}
	if CodesEqual("", "x") || CodesEqual("x", "") {
		t.Fatal("empty vs non-empty equal")
	}
	if !CodesEqual("abc", "abc") {
		t.Fatal("equal hashes not equal")
	}
	if CodesEqual("abc", "abd") || CodesEqual("abc", "abcd") {
		t.Fatal("different hashes equal")
	}
}

func TestGenerateRecoveryCodes(t *testing.T) {
	re := regexp.MustCompile(`^[a-z2-7]{4}(-[a-z2-7]{4}){3}$`)
	codes, hashes, err := GenerateRecoveryCodes(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != 10 || len(hashes) != 10 {
		t.Fatalf("got %d codes, %d hashes", len(codes), len(hashes))
	}
	seen := map[string]bool{}
	for i, c := range codes {
		if !re.MatchString(c) {
			t.Fatalf("bad format %q", c)
		}
		if hashes[i] != HashRecoveryCode(c) {
			t.Fatalf("hash %d does not match code", i)
		}
		if seen[c] || seen[hashes[i]] {
			t.Fatalf("duplicate code or hash at %d", i)
		}
		seen[c], seen[hashes[i]] = true, true
	}
	if c, h, err := GenerateRecoveryCodes(0); err != nil || len(c) != 0 || len(h) != 0 {
		t.Fatalf("n=0: %v %v %v", c, h, err)
	}
}

func TestHashRecoveryCodeNormalization(t *testing.T) {
	want := HashRecoveryCode("abcd-efgh-ijkl-mnop")
	for _, in := range []string{
		"ABCD-EFGH-IJKL-MNOP",
		"abcdefghijklmnop",
		"abcd efgh ijkl mnop",
		"  AbCd-eFgH ijkl-MNOP\n",
	} {
		if got := HashRecoveryCode(in); got != want {
			t.Fatalf("%q hashes differently", in)
		}
	}
	if HashRecoveryCode("abcd-efgh-ijkl-mnoq") == want {
		t.Fatal("different codes hash equal")
	}
	// A recovery hash must not equal a plain token hash of the same text.
	if HashRecoveryCode("abcdefghijklmnop") == HashToken("abcdefghijklmnop") {
		t.Fatal("recovery hash is not domain separated")
	}
}

func newTestBox(t *testing.T, key string) *SecretBox {
	t.Helper()
	b, err := NewSecretBox(key)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const testKey = "0123456789abcdef0123456789abcdef"

func TestSecretBoxRoundTrip(t *testing.T) {
	box := newTestBox(t, testKey)
	for _, pt := range [][]byte{[]byte(rfcSecret), {}, bytes.Repeat([]byte{0}, 1000)} {
		ct, err := box.Seal(pt, "totp:42")
		if err != nil {
			t.Fatal(err)
		}
		if len(pt) > 0 && bytes.Contains(ct, pt) {
			t.Fatal("ciphertext contains plaintext")
		}
		got, err := box.Open(ct, "totp:42")
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, pt) {
			t.Fatalf("round trip mismatch")
		}
	}
}

func TestSecretBoxWrongContextFails(t *testing.T) {
	box := newTestBox(t, testKey)
	ct, _ := box.Seal([]byte("secret"), "totp:1")
	if _, err := box.Open(ct, "totp:2"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("expected ErrDecrypt, got %v", err)
	}
	if _, err := box.Open(ct, ""); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("expected ErrDecrypt, got %v", err)
	}
}

func TestSecretBoxOtherKeyFails(t *testing.T) {
	ct, _ := newTestBox(t, testKey).Seal([]byte("secret"), "ctx")
	other := newTestBox(t, "ffffffffffffffffffffffffffffffff")
	if _, err := other.Open(ct, "ctx"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("expected ErrDecrypt, got %v", err)
	}
	// Same key text in a second box works.
	if _, err := newTestBox(t, testKey).Open(ct, "ctx"); err != nil {
		t.Fatalf("same key should open: %v", err)
	}
}

func TestSecretBoxTamperedFails(t *testing.T) {
	box := newTestBox(t, testKey)
	ct, _ := box.Seal([]byte("secret"), "ctx")
	for i := range ct {
		mod := bytes.Clone(ct)
		mod[i] ^= 0x01
		if _, err := box.Open(mod, "ctx"); !errors.Is(err, ErrDecrypt) {
			t.Fatalf("flip at byte %d accepted: %v", i, err)
		}
	}
}

func TestSecretBoxShortCiphertextFails(t *testing.T) {
	box := newTestBox(t, testKey)
	ct, _ := box.Seal([]byte("secret"), "ctx")
	for _, in := range [][]byte{nil, {}, {1}, ct[:11], ct[:27], ct[:len(ct)-1]} {
		if _, err := box.Open(in, "ctx"); !errors.Is(err, ErrDecrypt) {
			t.Fatalf("len %d: expected ErrDecrypt, got %v", len(in), err)
		}
	}
}

func TestSecretBoxShortKey(t *testing.T) {
	for _, k := range []string{"", "short", strings.Repeat("a", MinSecretKeyLength-1)} {
		if _, err := NewSecretBox(k); !errors.Is(err, ErrSecretKeyTooShort) {
			t.Fatalf("key len %d: expected ErrSecretKeyTooShort, got %v", len(k), err)
		}
	}
	if _, err := NewSecretBox(strings.Repeat("a", MinSecretKeyLength)); err != nil {
		t.Fatalf("minimum length key rejected: %v", err)
	}
}

func TestSecretBoxSealsDiffer(t *testing.T) {
	box := newTestBox(t, testKey)
	a, _ := box.Seal([]byte("same"), "ctx")
	b, _ := box.Seal([]byte("same"), "ctx")
	if bytes.Equal(a, b) {
		t.Fatal("two seals of the same plaintext are identical")
	}
}

func TestGenerateTOTPKeyIssuerWithColonAndSpaces(t *testing.T) {
	for _, issuer := range []string{"The Forge", "Acme: Code", "a:b:c", ":x:"} {
		key, err := GenerateTOTPKey(issuer, "alice")
		if err != nil {
			t.Fatalf("%q: %v", issuer, err)
		}
		parsed, err := otp.NewKeyFromURL(key.String())
		if err != nil {
			t.Fatalf("%q: bad URI %s: %v", issuer, key.String(), err)
		}
		if parsed.AccountName() != "alice" || strings.Contains(parsed.Issuer(), ":") || parsed.Issuer() == "" {
			t.Fatalf("%q: issuer=%q account=%q uri=%s", issuer, parsed.Issuer(), parsed.AccountName(), key.String())
		}
	}
	key, _ := GenerateTOTPKey("The Forge", "alice")
	if key.Issuer() != "The Forge" {
		t.Fatalf("issuer = %q", key.Issuer())
	}
}

// Stored secrets are bound to this text, so it must never change.
func TestTOTPContext(t *testing.T) {
	if got := TOTPContext(42); got != "totp:42" {
		t.Fatalf("TOTPContext(42) = %q", got)
	}
}
