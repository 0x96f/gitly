package api_test

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func buildFtypBox(major string, compatible ...string) []byte {
	size := uint32(16 + len(compatible)*4)
	buf := make([]byte, size)
	binary.BigEndian.PutUint32(buf[0:4], size)
	copy(buf[4:8], "ftyp")
	copy(buf[8:12], major)
	// bytes 12..16 are minor_version (0)
	for i, brand := range compatible {
		copy(buf[16+i*4:20+i*4], brand)
	}
	return buf
}

func pushRepoFiles(t *testing.T, env *testEnv, owner, password, repoName string, files map[string][]byte) {
	t.Helper()
	workDir := t.TempDir()
	remoteURL := strings.Replace(env.srv.URL, "http://", "http://"+owner+":"+password+"@", 1) + "/" + owner + "/" + repoName + ".git"
	runGitCmd(t, workDir, "clone", remoteURL, "repo")
	repoDir := filepath.Join(workDir, "repo")

	for relPath, content := range files {
		fullPath := filepath.Join(repoDir, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", relPath, err)
		}
		if err := os.WriteFile(fullPath, content, 0o644); err != nil {
			t.Fatalf("write %s: %v", relPath, err)
		}
	}

	runGitCmd(t, repoDir, "add", "-A")
	runGitCmd(t, repoDir, "commit", "-m", "Add raw image test fixtures")
	runGitCmd(t, repoDir, "push", "origin", "main")
}

func TestRawImageContentTypesAndSecurity(t *testing.T) {
	const (
		defaultCSP = "sandbox"
		svgCSP     = "default-src 'none'; style-src 'unsafe-inline'; sandbox"
	)

	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")

	createUserViaAdmin(t, boss, "alice", "alice@example.com", "AlicePass123!", "user")
	createUserViaAdmin(t, boss, "bob", "bob@example.com", "BobPass123!", "user")

	alice := env.newClient()
	alice.login("alice", "AlicePass123!")
	bob := env.newClient()
	bob.login("bob", "BobPass123!")
	guest := env.newClient()

	resp, data := alice.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":        "media",
		"is_private":  false,
		"init_readme": true,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create public repo: %d %s", resp.StatusCode, data)
	}

	resp, data = alice.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":        "private-assets",
		"is_private":  true,
		"init_readme": true,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create private repo: %d %s", resp.StatusCode, data)
	}

	plainSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><circle cx="8" cy="8" r="6"/></svg>`)
	prologSVG := append(
		[]byte{0xef, 0xbb, 0xbf},
		[]byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!-- logo comment -->\n<!DOCTYPE svg PUBLIC \"-//W3C//DTD SVG 1.1//EN\" \"http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd\">\n<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 10 10\"><rect width=\"10\" height=\"10\"/></svg>\n")...,
	)
	largeSVG := []byte("<svg xmlns=\"http://www.w3.org/2000/svg\"><!-- " + strings.Repeat("a", 5000) + " --><rect width=\"1\" height=\"1\"/></svg>")
	scriptSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)

	avifMajor := append(buildFtypBox("avif", "avif", "mif1"), []byte("payload-bytes")...)
	avifMif1 := append(buildFtypBox("mif1", "miaf", "avif", "MA1B"), []byte("payload-bytes")...)
	avifSpoofedAfterBox := append(buildFtypBox("mif1", "heic"), []byte("avif")...)
	pngBytes := validPNGBytes()

	htmlInSVG := []byte(`<!DOCTYPE html><html><script>alert(1)</script></html>`)
	htmlDoctypeBeforeSVG := []byte(`<!DOCTYPE html><svg xmlns="http://www.w3.org/2000/svg"></svg>`)
	xmlInSVG := []byte(`<?xml version="1.0"?><root><script/></root>`)
	nulBeforeSVG := []byte("\x00<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>")
	nulInsideSVG := []byte("<svg xmlns=\"http://www.w3.org/2000/svg\">\x00</svg>")
	htmlInAVIF := []byte(`<!DOCTYPE html><html><script>alert(1)</script></html>`)
	textInAVIF := []byte("plain text pretending to be avif\n")
	plainHTML := []byte(`<!DOCTYPE html><html><body>hello</body></html>`)
	plainXML := []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"></svg>`)

	publicFiles := map[string][]byte{
		"plain.svg":                plainSVG,
		"docs/prolog.SVG":          prologSVG,
		"large.svg":                largeSVG,
		"script.svg":               scriptSVG,
		"major.avif":               avifMajor,
		"compat.avif":              avifMif1,
		"icon.png":                 pngBytes,
		"hostile-html.svg":         htmlInSVG,
		"hostile-html-doctype.svg": htmlDoctypeBeforeSVG,
		"hostile-xml.svg":          xmlInSVG,
		"hostile-png.svg":          pngBytes,
		"hostile-nul-prefix.svg":   nulBeforeSVG,
		"hostile-nul-inner.svg":    nulInsideSVG,
		"hostile-html.avif":        htmlInAVIF,
		"hostile-text.avif":        textInAVIF,
		"hostile-box-end.avif":     avifSpoofedAfterBox,
		"page.html":                plainHTML,
		"doc.xml":                  plainXML,
	}
	pushRepoFiles(t, env, "alice", "AlicePass123!", "media", publicFiles)
	pushRepoFiles(t, env, "alice", "AlicePass123!", "private-assets", map[string][]byte{
		"secret.svg": plainSVG,
	})

	cases := []struct {
		name          string
		path          string
		wantCT        string
		forbidCT      string
		wantCSP       string
		wantExactBody []byte
	}{
		{
			name:          "plain svg",
			path:          "plain.svg",
			wantCT:        "image/svg+xml",
			wantCSP:       svgCSP,
			wantExactBody: plainSVG,
		},
		{
			name:          "svg with BOM, XML prolog, comment, and doctype",
			path:          "docs/prolog.SVG",
			wantCT:        "image/svg+xml",
			wantCSP:       svgCSP,
			wantExactBody: prologSVG,
		},
		{
			name:          "large svg streamed completely",
			path:          "large.svg",
			wantCT:        "image/svg+xml",
			wantCSP:       svgCSP,
			wantExactBody: largeSVG,
		},
		{
			name:          "svg with embedded script stays sandboxed",
			path:          "script.svg",
			wantCT:        "image/svg+xml",
			wantCSP:       svgCSP,
			wantExactBody: scriptSVG,
		},
		{
			name:          "avif major brand",
			path:          "major.avif",
			wantCT:        "image/avif",
			wantCSP:       defaultCSP,
			wantExactBody: avifMajor,
		},
		{
			name:          "avif mif1 compatible brand",
			path:          "compat.avif",
			wantCT:        "image/avif",
			wantCSP:       defaultCSP,
			wantExactBody: avifMif1,
		},
		{
			name:          "valid png",
			path:          "icon.png",
			wantCT:        "image/png",
			wantCSP:       defaultCSP,
			wantExactBody: pngBytes,
		},
		{
			name:          "hostile HTML disguised as svg",
			path:          "hostile-html.svg",
			wantCT:        "text/plain; charset=utf-8",
			forbidCT:      "image/svg+xml",
			wantCSP:       defaultCSP,
			wantExactBody: htmlInSVG,
		},
		{
			name:          "hostile HTML doctype before svg",
			path:          "hostile-html-doctype.svg",
			wantCT:        "text/plain; charset=utf-8",
			forbidCT:      "image/svg+xml",
			wantCSP:       defaultCSP,
			wantExactBody: htmlDoctypeBeforeSVG,
		},
		{
			name:          "hostile arbitrary XML disguised as svg",
			path:          "hostile-xml.svg",
			wantCT:        "text/plain; charset=utf-8",
			forbidCT:      "image/svg+xml",
			wantCSP:       defaultCSP,
			wantExactBody: xmlInSVG,
		},
		{
			name:          "hostile PNG disguised as svg",
			path:          "hostile-png.svg",
			wantCT:        "image/png",
			forbidCT:      "image/svg+xml",
			wantCSP:       defaultCSP,
			wantExactBody: pngBytes,
		},
		{
			name:          "hostile binary NUL prefix before svg",
			path:          "hostile-nul-prefix.svg",
			forbidCT:      "image/svg+xml",
			wantCSP:       defaultCSP,
			wantExactBody: nulBeforeSVG,
		},
		{
			name:          "hostile binary NUL inside svg",
			path:          "hostile-nul-inner.svg",
			forbidCT:      "image/svg+xml",
			wantCSP:       defaultCSP,
			wantExactBody: nulInsideSVG,
		},
		{
			name:          "hostile HTML disguised as avif",
			path:          "hostile-html.avif",
			wantCT:        "text/plain; charset=utf-8",
			forbidCT:      "image/avif",
			wantCSP:       defaultCSP,
			wantExactBody: htmlInAVIF,
		},
		{
			name:          "hostile plain text disguised as avif",
			path:          "hostile-text.avif",
			wantCT:        "text/plain; charset=utf-8",
			forbidCT:      "image/avif",
			wantCSP:       defaultCSP,
			wantExactBody: textInAVIF,
		},
		{
			name:          "hostile avif brand past ftyp box size",
			path:          "hostile-box-end.avif",
			forbidCT:      "image/avif",
			wantCSP:       defaultCSP,
			wantExactBody: avifSpoofedAfterBox,
		},
		{
			name:          "html file stays downgraded to text/plain",
			path:          "page.html",
			wantCT:        "text/plain; charset=utf-8",
			wantCSP:       defaultCSP,
			wantExactBody: plainHTML,
		},
		{
			name:          "xml file with svg root stays downgraded to text/plain",
			path:          "doc.xml",
			wantCT:        "text/plain; charset=utf-8",
			forbidCT:      "image/svg+xml",
			wantCSP:       defaultCSP,
			wantExactBody: plainXML,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ep := "/api/v1/repos/alice/media/raw?ref=main&path=" + url.QueryEscape(tc.path)
			resp, body := guest.do(http.MethodGet, ep, nil, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s: expected 200, got %d (%s)", ep, resp.StatusCode, string(body))
			}
			gotCT := resp.Header.Get("Content-Type")
			if tc.wantCT != "" && gotCT != tc.wantCT {
				t.Errorf("Content-Type = %q, want %q", gotCT, tc.wantCT)
			}
			if tc.forbidCT != "" && gotCT == tc.forbidCT {
				t.Errorf("Content-Type must not be %q", tc.forbidCT)
			}
			if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want %q", got, "nosniff")
			}
			if got := resp.Header.Get("Content-Security-Policy"); got != tc.wantCSP {
				t.Errorf("Content-Security-Policy = %q, want %q", got, tc.wantCSP)
			}
			if got := resp.Header.Get("Content-Length"); got != strconv.Itoa(len(tc.wantExactBody)) {
				t.Errorf("Content-Length = %q, want %d", got, len(tc.wantExactBody))
			}
			if !bytes.Equal(body, tc.wantExactBody) {
				t.Errorf("body mismatch: got %d bytes, want %d bytes", len(body), len(tc.wantExactBody))
			}
		})
	}

	t.Run("private repo svg visibility", func(t *testing.T) {
		ep := "/api/v1/repos/alice/private-assets/raw?ref=main&path=secret.svg"

		resp, _ := guest.do(http.MethodGet, ep, nil, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("guest GET private svg: expected 404, got %d", resp.StatusCode)
		}

		resp, _ = bob.do(http.MethodGet, ep, nil, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("non-collaborator GET private svg: expected 404, got %d", resp.StatusCode)
		}

		resp, body := alice.do(http.MethodGet, ep, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("owner GET private svg: expected 200, got %d (%s)", resp.StatusCode, string(body))
		}
		if got := resp.Header.Get("Content-Type"); got != "image/svg+xml" {
			t.Errorf("owner Content-Type = %q, want %q", got, "image/svg+xml")
		}
		if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("owner X-Content-Type-Options = %q, want %q", got, "nosniff")
		}
		if got := resp.Header.Get("Content-Security-Policy"); got != svgCSP {
			t.Errorf("owner Content-Security-Policy = %q, want %q", got, svgCSP)
		}
		if !bytes.Equal(body, plainSVG) {
			t.Errorf("owner body mismatch: got %q, want %q", string(body), string(plainSVG))
		}
	})
}
