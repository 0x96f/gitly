package api_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"gitly/internal/db"
)

const avatarMaxSize = 1 << 20

func pngFixture(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func jpegFixture(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

// putAvatar sends a multipart PUT to /api/v1/user/avatar.
func putAvatar(t *testing.T, c *apiClient, filename string, content []byte) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatalf("write multipart file: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	req, err := http.NewRequest(http.MethodPut, c.base+"/api/v1/user/avatar", &buf)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	} else {
		req.Header.Set("X-Gitly-CSRF", "1")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		t.Fatalf("avatar upload: %v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read avatar response: %v", err)
	}
	return resp, data
}

// avatarURLFrom returns user.avatar_url from a {"user": ...} response.
func avatarURLFrom(t *testing.T, data []byte) string {
	t.Helper()
	var body struct {
		User struct {
			Username  string `json:"username"`
			Email     string `json:"email"`
			AvatarURL string `json:"avatar_url"`
		} `json:"user"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		t.Fatalf("decode user response %s: %v", data, err)
	}
	if body.User.Username == "" {
		t.Fatalf("response has no user: %s", data)
	}
	return body.User.AvatarURL
}

func uploadAvatarOK(t *testing.T, c *apiClient, filename string, content []byte) string {
	t.Helper()
	resp, data := putAvatar(t, c, filename, content)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload %s: %d %s", filename, resp.StatusCode, data)
	}
	url := avatarURLFrom(t, data)
	if !strings.HasPrefix(url, "/api/v1/avatars/avatar-") {
		t.Fatalf("avatar_url = %q", url)
	}
	if !strings.Contains(string(data), `"email"`) {
		t.Fatalf("response lacks private user fields: %s", data)
	}
	return url
}

func avatarKey(url string) string { return strings.TrimPrefix(url, "/api/v1/avatars/") }

func TestAvatarUploadPNGAndServe(t *testing.T) {
	env, boss, fake := attachmentEnv(t, false)
	img := pngFixture(t, 8, 8)
	url := uploadAvatarOK(t, boss, "me.PNG", img)
	if !strings.HasSuffix(url, ".png") {
		t.Fatalf("avatar_url = %q, want .png key", url)
	}
	if fake.types[avatarKey(url)] != "image/png" {
		t.Fatalf("stored type = %q", fake.types[avatarKey(url)])
	}

	resp, data := boss.do(http.MethodGet, "/api/v1/auth/me", nil, nil)
	if resp.StatusCode != http.StatusOK || avatarURLFrom(t, data) != url {
		t.Fatalf("auth/me: %d %s, want avatar_url %s", resp.StatusCode, data, url)
	}

	// Avatars are as public as user profiles.
	anon := env.newClient()
	resp, data = anon.do(http.MethodGet, "/api/v1/users/boss", nil, nil)
	if resp.StatusCode != http.StatusOK || avatarURLFrom(t, data) != url {
		t.Fatalf("profile: %d %s", resp.StatusCode, data)
	}
	resp, body := anon.do(http.MethodGet, url, nil, nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, img) {
		t.Fatalf("get avatar: %d", resp.StatusCode)
	}
	for k, want := range map[string]string{
		"Content-Type":            "image/png",
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "default-src 'none'; sandbox",
		"Cache-Control":           "public, max-age=31536000, immutable",
	} {
		if got := resp.Header.Get(k); got != want {
			t.Fatalf("%s = %q, want %q", k, got, want)
		}
	}
}

func TestAvatarUploadJPEG(t *testing.T) {
	_, boss, _ := attachmentEnv(t, false)
	img := jpegFixture(t, 4, 4)
	for _, name := range []string{"a.jpg", "b.jpeg"} {
		url := uploadAvatarOK(t, boss, name, img)
		if !strings.HasSuffix(url, ".jpg") {
			t.Fatalf("%s: avatar_url = %q, want .jpg key", name, url)
		}
		resp, body := boss.do(http.MethodGet, url, nil, nil)
		if resp.StatusCode != http.StatusOK || !bytes.Equal(body, img) || resp.Header.Get("Content-Type") != "image/jpeg" {
			t.Fatalf("%s: get avatar: %d %q", name, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
}

func TestAvatarReplaceDeletesOldObject(t *testing.T) {
	_, boss, fake := attachmentEnv(t, false)
	first := uploadAvatarOK(t, boss, "a.png", pngFixture(t, 2, 2))
	second := uploadAvatarOK(t, boss, "b.png", pngFixture(t, 3, 3))
	if first == second {
		t.Fatalf("second upload reused URL %s", first)
	}
	if _, ok := fake.objects[avatarKey(first)]; ok {
		t.Fatalf("old avatar object %s still in storage", avatarKey(first))
	}
	if _, ok := fake.objects[avatarKey(second)]; !ok {
		t.Fatalf("new avatar object %s missing", avatarKey(second))
	}
	if n, _, _ := fake.snapshot(); n != 1 {
		t.Fatalf("storage holds %d objects, want 1", n)
	}
	if resp, _ := boss.do(http.MethodGet, first, nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("old avatar URL: %d, want 404", resp.StatusCode)
	}
}

func TestAvatarDelete(t *testing.T) {
	_, boss, fake := attachmentEnv(t, false)
	url := uploadAvatarOK(t, boss, "a.png", pngFixture(t, 2, 2))

	resp, data := boss.do(http.MethodDelete, "/api/v1/user/avatar", nil, nil)
	if resp.StatusCode != http.StatusOK || avatarURLFrom(t, data) != "" {
		t.Fatalf("delete: %d %s", resp.StatusCode, data)
	}
	if n, _, _ := fake.snapshot(); n != 0 {
		t.Fatalf("storage holds %d objects after delete", n)
	}
	if resp, _ := boss.do(http.MethodGet, url, nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted avatar URL: %d, want 404", resp.StatusCode)
	}
	// Deleting again is fine.
	if resp, data := boss.do(http.MethodDelete, "/api/v1/user/avatar", nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("second delete: %d %s", resp.StatusCode, data)
	}
}

func TestAvatarSizeLimit(t *testing.T) {
	_, boss, fake := attachmentEnv(t, false)
	img := pngFixture(t, 2, 2)
	exact := append(append([]byte(nil), img...), make([]byte, avatarMaxSize-len(img))...)
	uploadAvatarOK(t, boss, "exact.png", exact)

	resp, data := putAvatar(t, boss, "big.png", append(exact, 0))
	if resp.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(string(data), "1MB") {
		t.Fatalf("1 MiB + 1: %d %s, want 413", resp.StatusCode, data)
	}
	resp, data = putAvatar(t, boss, "huge.png", append(exact, make([]byte, 200<<10)...))
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("1.2 MiB: %d %s, want 413", resp.StatusCode, data)
	}
	resp, data = putAvatar(t, boss, "empty.png", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty: %d %s, want 400", resp.StatusCode, data)
	}
	if n, _, _ := fake.snapshot(); n != 1 {
		t.Fatalf("storage holds %d objects, want only the accepted one", n)
	}
}

func TestAvatarRejectsHostileContent(t *testing.T) {
	_, boss, fake := attachmentEnv(t, false)
	pngBytes := pngFixture(t, 2, 2)
	gif := []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;")
	webp := append([]byte("RIFF\x1a\x00\x00\x00WEBPVP8 "), make([]byte, 14)...)
	cases := []struct {
		name, filename string
		content        []byte
	}{
		{"html as png", "x.png", []byte("<html><script>alert(1)</script></html>")},
		{"svg as png", "x.png", []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`)},
		{"svg extension", "x.svg", pngBytes},
		{"gif as png", "x.png", gif},
		{"gif extension", "x.gif", gif},
		{"webp as png", "x.png", webp},
		{"webp extension", "x.webp", webp},
		{"png as jpg", "x.jpg", pngBytes},
		{"jpeg as png", "x.png", jpegFixture(t, 2, 2)},
		{"no extension", "avatar", pngBytes},
		{"truncated png", "x.png", pngBytes[:16]},
		{"too wide", "x.png", pngFixture(t, 4097, 1)},
		{"too tall", "x.png", pngFixture(t, 1, 4097)},
	}
	for _, tc := range cases {
		resp, data := putAvatar(t, boss, tc.filename, tc.content)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", tc.name, resp.StatusCode, data)
		}
	}
	if n, _, _ := fake.snapshot(); n != 0 {
		t.Fatalf("rejected uploads left %d objects in storage", n)
	}
	resp, data := boss.do(http.MethodGet, "/api/v1/auth/me", nil, nil)
	if resp.StatusCode != http.StatusOK || avatarURLFrom(t, data) != "" {
		t.Fatalf("avatar set after rejected uploads: %s", data)
	}
}

func TestAvatarGetRejectsNonAvatarKeys(t *testing.T) {
	_, boss, fake := attachmentEnv(t, false)
	resp, data := uploadRawFile(t, boss, "/api/v1/repos/boss/files/attachments", "a.png", validPNGBytes())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload attachment: %d %s", resp.StatusCode, data)
	}
	attID := decodeMap(t, data)["id"].(string)
	// A well-formed avatar key whose object exists but that no user points to.
	orphan := "avatar-00000000-0000-4000-8000-000000000000.png"
	fake.objects[orphan] = validPNGBytes()

	for _, key := range []string{
		attID,
		attID + ".png",
		"avatar-" + attID + ".png",
		orphan,
		"avatar-11111111-1111-4111-8111-111111111111.jpg",
		"..%2F..%2Fetc%2Fpasswd",
		"avatar-..%2F" + attID + ".png",
		"%2e%2e",
		"avatar-00000000-0000-4000-8000-000000000000.PNG",
		"avatar-00000000-0000-4000-8000-000000000000.svg",
		"avatar-00000000-0000-4000-8000-000000000000.png.html",
	} {
		resp, body := boss.do(http.MethodGet, "/api/v1/avatars/"+key, nil, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("key %q: %d %s, want 404", key, resp.StatusCode, body)
		}
	}
	if _, opens, _ := fake.snapshot(); len(opens) != 0 {
		t.Fatalf("storage opened for non-avatar keys: %v", opens)
	}
}

func TestAvatarUploadAuth(t *testing.T) {
	env, boss, fake := attachmentEnv(t, false)
	img := pngFixture(t, 2, 2)

	anon := env.newClient()
	if resp, data := putAvatar(t, anon, "a.png", img); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous PUT: %d %s, want 401", resp.StatusCode, data)
	}
	if resp, data := anon.do(http.MethodDelete, "/api/v1/user/avatar", nil, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous DELETE: %d %s, want 401", resp.StatusCode, data)
	}

	mkPAT := func(scopes ...string) *apiClient {
		resp, data := boss.do(http.MethodPost, "/api/v1/user/tokens", map[string]any{"name": "t-" + strings.Join(scopes, "-"), "scopes": scopes}, nil)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create PAT: %d %s", resp.StatusCode, data)
		}
		c := env.newClient()
		c.bearer = decodeMap(t, data)["plaintext_token"].(string)
		return c
	}
	ro := mkPAT("repo:read")
	if resp, data := putAvatar(t, ro, "a.png", img); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("repo:read PAT PUT: %d %s, want 403", resp.StatusCode, data)
	}
	if resp, data := ro.do(http.MethodDelete, "/api/v1/user/avatar", nil, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("repo:read PAT DELETE: %d %s, want 403", resp.StatusCode, data)
	}
	if n, _, _ := fake.snapshot(); n != 0 {
		t.Fatalf("unauthorized uploads stored %d objects", n)
	}

	rw := mkPAT("repo:read", "repo:write")
	uploadAvatarOK(t, rw, "a.png", img)
}

func TestAvatarDBFailureDeletesNewObject(t *testing.T) {
	env, boss, fake := attachmentEnv(t, false)
	first := uploadAvatarOK(t, boss, "a.png", pngFixture(t, 2, 2))

	conn, err := db.Open(env.cfg.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(`CREATE TRIGGER fail_avatar BEFORE UPDATE OF avatar_key ON users
		BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatal(err)
	}

	resp, data := putAvatar(t, boss, "b.png", pngFixture(t, 3, 3))
	if resp.StatusCode < 500 {
		t.Fatalf("upload: %d %s, want a server error", resp.StatusCode, data)
	}
	n, _, deletes := fake.snapshot()
	if n != 1 || len(deletes) != 1 || deletes[0] == avatarKey(first) {
		t.Fatalf("objects=%d deletes=%v, want only the new orphan deleted", n, deletes)
	}
	if _, ok := fake.objects[avatarKey(first)]; !ok {
		t.Fatalf("old avatar object was removed after a failed update")
	}
}
