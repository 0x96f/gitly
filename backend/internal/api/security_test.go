package api_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"gitly/internal/auth"
	"gitly/internal/config"
	"gitly/internal/gitssh"
	"gitly/internal/store"
)

func createUserViaAdmin(t *testing.T, admin *apiClient, username, email, password, role string) int64 {
	t.Helper()
	if role == "" {
		role = "user"
	}
	resp, data := admin.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"username":     username,
		"email":        email,
		"display_name": username,
		"role":         role,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create user %s failed (%d): %s", username, resp.StatusCode, string(data))
	}
	id := int64(decodeMap(t, data)["user"].(map[string]any)["id"].(float64))

	// The user sets their password from the invite email.
	user := admin.env.newClient()
	ticket := user.claimLink(admin.env.linkToken(email))
	if resp, data := user.completeSetup(ticket, password); resp.StatusCode != http.StatusOK {
		t.Fatalf("set password for %s failed (%d): %s", username, resp.StatusCode, string(data))
	}
	return id
}

func generateSSHKeyPair(t *testing.T) (pubAuthorized string, signer ssh.Signer) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("ssh.NewPublicKey: %v", err)
	}
	signer, err = ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("ssh.NewSignerFromKey: %v", err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))), signer
}

func startTestSSHServer(t *testing.T, env *testEnv) (*gitssh.Server, string) {
	t.Helper()
	srv, err := gitssh.NewServer("127.0.0.1:0", env.cfg.SSHHostKeyPath(), env.engine, env.apiSrv.Transport().SSHBackend())
	if err != nil {
		t.Fatalf("gitssh.NewServer: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ssh: %v", err)
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()
	t.Cleanup(func() {
		_ = srv.Close()
		<-errCh
	})
	return srv, ln.Addr().String()
}

func validPNGBytes() []byte {
	return []byte{
		0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n',
		0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R',
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53, 0xde,
	}
}

func uploadRawFile(t *testing.T, c *apiClient, endpoint, filename string, content []byte) (*http.Response, []byte) {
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

	req, err := http.NewRequest(http.MethodPost, c.base+endpoint, &buf)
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
		t.Fatalf("upload request failed: %v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read upload response: %v", err)
	}
	return resp, data
}

func TestSecurityGitPathTraversalSymlinksAndFlagInjection(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")

	createUserViaAdmin(t, boss, "alice", "alice@example.com", "AlicePass123!", "user")
	alice := env.newClient()
	alice.login("alice", "AlicePass123!")

	// Alice creates a public repo and a private repo.
	resp, data := alice.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":        "attack-target",
		"is_private":  false,
		"init_readme": true,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create public repo: %d %s", resp.StatusCode, data)
	}
	resp, data = alice.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name":        "ssh-secret",
		"is_private":  true,
		"init_readme": true,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create private repo: %d %s", resp.StatusCode, data)
	}

	// Create a host file outside the repo with a unique canary secret.
	const hostSecretCanary = "HOST_SECRET_CANARY_98765_DO_NOT_LEAK"
	hostSecretFile := filepath.Join(t.TempDir(), "host-secret.txt")
	if err := os.WriteFile(hostSecretFile, []byte(hostSecretCanary+"\n"), 0o600); err != nil {
		t.Fatalf("write host secret file: %v", err)
	}

	// Push symlinks pointing to /etc/passwd and hostSecretFile into the repo.
	workDir := t.TempDir()
	remoteURL := strings.Replace(env.srv.URL, "http://", "http://alice:AlicePass123!@", 1) + "/alice/attack-target.git"
	runGitCmd(t, workDir, "clone", remoteURL, "repo")
	repoDir := filepath.Join(workDir, "repo")

	if err := os.Symlink("/etc/passwd", filepath.Join(repoDir, "link_passwd")); err != nil {
		t.Fatalf("symlink /etc/passwd: %v", err)
	}
	if err := os.Symlink(hostSecretFile, filepath.Join(repoDir, "link_secret")); err != nil {
		t.Fatalf("symlink host secret: %v", err)
	}
	// Replace README.md with a symlink to hostSecretFile to test FindReadme safety.
	if err := os.Remove(filepath.Join(repoDir, "README.md")); err != nil {
		t.Fatalf("remove README.md: %v", err)
	}
	if err := os.Symlink(hostSecretFile, filepath.Join(repoDir, "README.md")); err != nil {
		t.Fatalf("symlink README.md: %v", err)
	}
	runGitCmd(t, repoDir, "add", "-A")
	runGitCmd(t, repoDir, "commit", "-m", "Add malicious symlinks")
	runGitCmd(t, repoDir, "push", "origin", "main")

	guest := env.newClient()

	// 1. Path traversal attacks across tree, blob, raw, commits.
	traversalPaths := []string{
		"../../etc/passwd",
		"a/../../../etc/passwd",
		"/etc/passwd",
		"/",
		"foo\x00bar",
		`..\etc\passwd`,
		"dir/./file",
	}
	for _, p := range traversalPaths {
		q := url.QueryEscape(p)
		for _, ep := range []string{
			"/api/v1/repos/alice/attack-target/tree?ref=main&path=" + q,
			"/api/v1/repos/alice/attack-target/blob?ref=main&path=" + q,
			"/api/v1/repos/alice/attack-target/raw?ref=main&path=" + q,
			"/api/v1/repos/alice/attack-target/commits?ref=main&path=" + q,
		} {
			resp, body := guest.do(http.MethodGet, ep, nil, nil)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("traversal %q on %s: expected 400, got %d (%s)", p, ep, resp.StatusCode, string(body))
			}
		}
	}

	// 2. Symlink in git repo MUST NEVER read host files via blob, raw, tree, overview, or archive.
	for _, linkName := range []string{"link_passwd", "link_secret", "README.md"} {
		resp, blobBody := guest.do(http.MethodGet, "/api/v1/repos/alice/attack-target/blob?ref=main&path="+linkName, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("blob %s: expected 200, got %d (%s)", linkName, resp.StatusCode, string(blobBody))
		}
		if strings.Contains(string(blobBody), hostSecretCanary) || strings.Contains(string(blobBody), "root:") {
			t.Fatalf("symlink %s leaked host file contents via blob: %s", linkName, string(blobBody))
		}

		resp, rawBody := guest.do(http.MethodGet, "/api/v1/repos/alice/attack-target/raw?ref=main&path="+linkName, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("raw %s: expected 200, got %d", linkName, resp.StatusCode)
		}
		if strings.Contains(string(rawBody), hostSecretCanary) || strings.Contains(string(rawBody), "root:") {
			t.Fatalf("symlink %s leaked host file contents via raw: %s", linkName, string(rawBody))
		}

		// Treating symlink as tree directory must return 404.
		resp, _ = guest.do(http.MethodGet, "/api/v1/repos/alice/attack-target/tree?ref=main&path="+linkName, nil, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("tree on symlink %s: expected 404, got %d", linkName, resp.StatusCode)
		}
	}

	// Overview (README) must not dereference README.md symlink to host file.
	resp, ovBody := guest.do(http.MethodGet, "/api/v1/repos/alice/attack-target/overview", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview: expected 200, got %d", resp.StatusCode)
	}
	if strings.Contains(string(ovBody), hostSecretCanary) {
		t.Fatalf("overview README symlink leaked host file contents: %s", string(ovBody))
	}

	// Archive tar.gz must keep symlink as tar.TypeSymlink, never dereference host secret.
	resp, tgzBody := guest.do(http.MethodGet, "/api/v1/repos/alice/attack-target/archive/main?format=tar.gz", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("archive tar.gz: expected 200, got %d", resp.StatusCode)
	}
	gzr, err := gzip.NewReader(bytes.NewReader(tgzBody))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	tr := tar.NewReader(gzr)
	sawSymlink := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		if strings.HasSuffix(hdr.Name, "/link_secret") {
			if hdr.Typeflag != tar.TypeSymlink {
				t.Fatalf("expected link_secret in archive to be symlink, got typeflag=%v", hdr.Typeflag)
			}
			sawSymlink = true
		}
		content, _ := io.ReadAll(tr)
		if strings.Contains(string(content), hostSecretCanary) || strings.Contains(string(content), "root:") {
			t.Fatalf("archive entry %s leaked host file contents!", hdr.Name)
		}
	}
	_ = gzr.Close()
	if !sawSymlink {
		t.Fatalf("expected link_secret symlink entry in tar archive")
	}

	// 3. Git flag injection and shell metacharacter injection in refs.
	pwnFile := filepath.Join(t.TempDir(), "pwned")
	badRefs := []string{
		"--output=" + pwnFile,
		"--upload-pack=touch " + pwnFile,
		"-n1",
		"HEAD;id",
		"$(id)",
		"`id`",
		"main|id",
		".hidden",
	}
	for _, badRef := range badRefs {
		q := url.QueryEscape(badRef)
		for _, ep := range []string{
			"/api/v1/repos/alice/attack-target/overview?ref=" + q,
			"/api/v1/repos/alice/attack-target/tree?ref=" + q,
			"/api/v1/repos/alice/attack-target/blob?ref=" + q + "&path=link_passwd",
			"/api/v1/repos/alice/attack-target/raw?ref=" + q + "&path=link_passwd",
			"/api/v1/repos/alice/attack-target/commits?ref=" + q,
			"/api/v1/repos/alice/attack-target/compare?base=main&head=" + q,
			"/api/v1/repos/alice/attack-target/compare?base=" + q + "&head=main",
		} {
			resp, body := guest.do(http.MethodGet, ep, nil, nil)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("bad ref %q on %s: expected 400, got %d (%s)", badRef, ep, resp.StatusCode, string(body))
			}
		}

		// Archive path parameter with flag injection.
		resp, _ = guest.do(http.MethodGet, "/api/v1/repos/alice/attack-target/archive/"+url.PathEscape(badRef)+"?format=tar.gz", nil, nil)
		if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusNotFound {
			t.Fatalf("bad archive ref %q: expected 400/404, got %d", badRef, resp.StatusCode)
		}
	}
	if _, err := os.Stat(pwnFile); !os.IsNotExist(err) {
		t.Fatalf("flag injection created %s!", pwnFile)
	}

	// 4. SSH exec command injection & private repo non-enumeration.
	_, sshAddr := startTestSSHServer(t, env)
	alicePub, aliceSigner := generateSSHKeyPair(t)
	bossPub, bossSigner := generateSSHKeyPair(t)

	resp, data = alice.do(http.MethodPost, "/api/v1/user/ssh-keys", map[string]string{
		"title": "alice-key", "public_key": alicePub,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register alice ssh key: %d %s", resp.StatusCode, data)
	}
	resp, data = boss.do(http.MethodPost, "/api/v1/user/ssh-keys", map[string]string{
		"title": "boss-key", "public_key": bossPub,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register boss ssh key: %d %s", resp.StatusCode, data)
	}

	sshClient, err := ssh.Dial("tcp", sshAddr, &ssh.ClientConfig{
		User:            "git",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(aliceSigner)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatalf("ssh dial alice: %v", err)
	}
	defer sshClient.Close()

	maliciousSSHCommands := []string{
		"git-upload-pack 'alice/attack-target.git; id'",
		"git-upload-pack '--option'",
		"sh",
		"sh -c 'id'",
		"git-upload-pack '../other/repo.git'",
		"git-upload-pack 'alice/../bob/repo.git'",
		"git-upload-pack 'alice/attack-target.git' --upload-pack=id",
		"git-receive-pack 'alice/attack-target.git && id'",
	}
	for _, cmd := range maliciousSSHCommands {
		sess, err := sshClient.NewSession()
		if err != nil {
			t.Fatalf("NewSession: %v", err)
		}
		out, err := sess.CombinedOutput(cmd)
		_ = sess.Close()
		if err == nil {
			t.Fatalf("SSH command %q succeeded unexpectedly: %s", cmd, string(out))
		}
		if !strings.Contains(string(out), "invalid git command") {
			t.Fatalf("SSH command %q unexpected stderr: %q", cmd, string(out))
		}
	}

	// Non-collaborator admin over SSH must get "repository not found" (not "permission denied") on private repo.
	bossSSH, err := ssh.Dial("tcp", sshAddr, &ssh.ClientConfig{
		User:            "git",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(bossSigner)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatalf("ssh dial boss: %v", err)
	}
	defer bossSSH.Close()

	for _, cmd := range []string{
		"git-upload-pack 'alice/ssh-secret.git'",
		"git-receive-pack 'alice/ssh-secret.git'",
	} {
		sess, err := bossSSH.NewSession()
		if err != nil {
			t.Fatalf("boss NewSession: %v", err)
		}
		out, err := sess.CombinedOutput(cmd)
		_ = sess.Close()
		if err == nil {
			t.Fatalf("non-collaborator admin SSH %q succeeded unexpectedly!", cmd)
		}
		if !strings.Contains(string(out), "repository not found") {
			t.Fatalf("expected 'repository not found' to avoid private repo enumeration on %q, got: %q", cmd, string(out))
		}
	}
}

func TestSecurityPrivateRepoIsolationGuestRestrictionsAndNoLeakage(t *testing.T) {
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

	// Alice creates a private repo and a public repo; Bob creates a public repo.
	resp, data := alice.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "vault", "is_private": true, "init_readme": true,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create alice/vault: %d %s", resp.StatusCode, data)
	}
	resp, data = alice.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "openlib", "is_private": false, "init_readme": true,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create alice/openlib: %d %s", resp.StatusCode, data)
	}
	resp, data = bob.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "bobpub", "is_private": false, "init_readme": true,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create bob/bobpub: %d %s", resp.StatusCode, data)
	}

	// Push a branch + tag to alice/vault and alice/openlib so commits, branches, tags, PRs exist.
	pushBranchAndTag := func(repoName string) string {
		wd := t.TempDir()
		rem := strings.Replace(env.srv.URL, "http://", "http://alice:AlicePass123!@", 1) + "/alice/" + repoName + ".git"
		runGitCmd(t, wd, "clone", rem, "r")
		rd := filepath.Join(wd, "r")
		runGitCmd(t, rd, "checkout", "-b", "feat")
		_ = os.WriteFile(filepath.Join(rd, "secret.txt"), []byte("classified-"+repoName+"\n"), 0o600)
		runGitCmd(t, rd, "add", "secret.txt")
		runGitCmd(t, rd, "commit", "-m", "Add secret")
		sha := runGitCmd(t, rd, "rev-parse", "HEAD")
		runGitCmd(t, rd, "tag", "v1.0.0")
		runGitCmd(t, rd, "push", "origin", "feat", "v1.0.0")
		return sha
	}
	vaultSHA := pushBranchAndTag("vault")
	_ = pushBranchAndTag("openlib")

	// Create issue, PR, and attachment in alice/vault (private).
	resp, data = alice.do(http.MethodPost, "/api/v1/repos/alice/vault/issues", map[string]any{
		"title": "Private Issue", "body": "Secret body",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create private issue: %d %s", resp.StatusCode, data)
	}
	resp, data = alice.do(http.MethodPost, "/api/v1/repos/alice/vault/pulls", map[string]any{
		"title": "Private PR", "base_branch": "main", "head_branch": "feat",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create private PR: %d %s", resp.StatusCode, data)
	}
	resp, attData := uploadRawFile(t, alice, "/api/v1/repos/alice/vault/attachments", "secret.png", validPNGBytes())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload private attachment: %d %s", resp.StatusCode, attData)
	}
	vaultAttID := decodeMap(t, attData)["id"].(string)

	// Create issue, PR, star, and PAT for alice/openlib (for leakage assertions).
	alice.do(http.MethodPost, "/api/v1/repos/alice/openlib/issues", map[string]any{
		"title": "Public Issue", "body": "Hello",
	}, nil)
	alice.do(http.MethodPost, "/api/v1/repos/alice/openlib/pulls", map[string]any{
		"title": "Public PR", "base_branch": "main", "head_branch": "feat",
	}, nil)
	alice.do(http.MethodPut, "/api/v1/repos/alice/openlib/star", nil, nil)
	alice.do(http.MethodPost, "/api/v1/user/tokens", map[string]any{
		"name": "leak-check", "scopes": []string{"repo:read"},
	}, nil)

	// 1. Private repo isolation: Guest, Bob, AND non-collaborator Admin MUST get 404 everywhere.
	privateEndpoints := []string{
		"/api/v1/repos/alice/vault",
		"/api/v1/repos/alice/vault/overview",
		"/api/v1/repos/alice/vault/tree?ref=main",
		"/api/v1/repos/alice/vault/blob?ref=main&path=README.md",
		"/api/v1/repos/alice/vault/raw?ref=main&path=README.md",
		"/api/v1/repos/alice/vault/commits?ref=main",
		"/api/v1/repos/alice/vault/commits/" + vaultSHA,
		"/api/v1/repos/alice/vault/branches",
		"/api/v1/repos/alice/vault/tags",
		"/api/v1/repos/alice/vault/archive/main?format=tar.gz",
		"/api/v1/repos/alice/vault/stars",
		"/api/v1/repos/alice/vault/forks",
		"/api/v1/repos/alice/vault/issues",
		"/api/v1/repos/alice/vault/issues/1",
		"/api/v1/repos/alice/vault/pulls",
		"/api/v1/repos/alice/vault/pulls/2",
		"/api/v1/repos/alice/vault/pulls/2/diff",
		"/api/v1/repos/alice/vault/compare?base=main&head=feat",
		// Cross-fork exfiltration attempt: public base repo comparing against private head_repo!
		"/api/v1/repos/bob/bobpub/compare?base=main&head=feat&head_repo=alice/vault",
		"/api/v1/attachments/" + vaultAttID,
	}

	for _, actor := range []struct {
		name   string
		client *apiClient
	}{
		{"guest", guest},
		{"bob", bob},
		{"non-collaborator-admin", boss},
	} {
		for _, ep := range privateEndpoints {
			resp, body := actor.client.do(http.MethodGet, ep, nil, nil)
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("%s GET %s: expected 404, got %d (%s)", actor.name, ep, resp.StatusCode, string(body))
			}
		}

		// Cross-fork PR creation attempting to pull commits out of private head_repo alice/vault.
		if actor.name != "guest" {
			resp, body := actor.client.do(http.MethodPost, "/api/v1/repos/bob/bobpub/pulls", map[string]any{
				"title":       "Exfil PR",
				"base_branch": "main",
				"head_branch": "feat",
				"head_repo":   "alice/vault",
			}, nil)
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("%s cross-fork PR from private head_repo: expected 404, got %d (%s)", actor.name, resp.StatusCode, string(body))
			}
		}
	}

	// Non-collaborator Bob and Admin MUST get 404 on Git Smart HTTP for private repo.
	for _, cred := range [][2]string{{"bob", "BobPass123!"}, {"boss", boss.gitToken()}} {
		for _, svc := range []string{"git-upload-pack", "git-receive-pack"} {
			req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/alice/vault.git/info/refs?service="+svc, nil)
			req.SetBasicAuth(cred[0], cred[1])
			r, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("git http %s: %v", svc, err)
			}
			_ = r.Body.Close()
			if r.StatusCode != http.StatusNotFound {
				t.Fatalf("%s git http %s on private repo: expected 404, got %d", cred[0], svc, r.StatusCode)
			}
		}
	}

	// 2. Guest restrictions.
	for _, ep := range []string{
		"/api/v1/user/dashboard",
		"/api/v1/users/search?q=alice",
		"/api/v1/admin/users",
		"/api/v1/user/ssh-keys",
		"/api/v1/user/tokens",
	} {
		resp, _ = guest.do(http.MethodGet, ep, nil, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("guest GET %s: expected 401, got %d", ep, resp.StatusCode)
		}
	}
	for _, m := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/repos", map[string]any{"name": "guestrepo"}},
		{http.MethodPut, "/api/v1/repos/alice/openlib/star", nil},
		{http.MethodPost, "/api/v1/repos/alice/openlib/fork", nil},
		{http.MethodPost, "/api/v1/repos/alice/openlib/issues", map[string]any{"title": "spam"}},
		{http.MethodPost, "/api/v1/repos/alice/openlib/pulls", map[string]any{"title": "spam", "base_branch": "main", "head_branch": "feat"}},
		{http.MethodPatch, "/api/v1/user/profile", map[string]any{"display_name": "anon"}},
	} {
		resp, _ = guest.do(m.method, m.path, m.body, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("guest %s %s: expected 401, got %d", m.method, m.path, resp.StatusCode)
		}
	}

	// 3. Public endpoints MUST NEVER leak email, password_hash, or token_hash.
	publicCheckEndpoints := []struct {
		client *apiClient
		path   string
	}{
		{guest, "/api/v1/users/alice"},
		{bob, "/api/v1/users/alice"},
		{bob, "/api/v1/users/search?q=alice"},
		{guest, "/api/v1/repos/alice/openlib"},
		{guest, "/api/v1/repos/alice/openlib/issues"},
		{guest, "/api/v1/repos/alice/openlib/issues/1"},
		{guest, "/api/v1/repos/alice/openlib/pulls"},
		{guest, "/api/v1/repos/alice/openlib/pulls/2"},
		{guest, "/api/v1/repos/alice/openlib/stars"},
	}
	for _, tc := range publicCheckEndpoints {
		resp, raw := tc.client.do(http.MethodGet, tc.path, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: expected 200, got %d (%s)", tc.path, resp.StatusCode, string(raw))
		}
		s := string(raw)
		for _, forbidden := range []string{"alice@example.com", "password_hash", "$argon2id$", "token_hash"} {
			if strings.Contains(s, forbidden) {
				t.Fatalf("GET %s leaked %q in payload: %s", tc.path, forbidden, s)
			}
		}
	}

	// Token listing must never expose token_hash.
	resp, tokRaw := alice.do(http.MethodGet, "/api/v1/user/tokens", nil, nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(tokRaw), "token_hash") {
		t.Fatalf("GET /user/tokens leaked token_hash or failed: %d %s", resp.StatusCode, string(tokRaw))
	}
}

func TestSecurityCSRFInvitesDisabledAccountsAndPATScopes(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")

	createUserViaAdmin(t, boss, "alice", "alice@example.com", "AlicePass123!", "user")
	bobID := createUserViaAdmin(t, boss, "bob", "bob@example.com", "BobPass123!", "user")

	alice := env.newClient()
	alice.login("alice", "AlicePass123!")
	bob := env.newClient()
	bob.login("bob", "BobPass123!")

	// Alice creates a private repo for testing.
	resp, data := alice.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "guarded", "is_private": true, "init_readme": true,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repo: %d %s", resp.StatusCode, data)
	}

	// 1. CSRF checks across POST, PUT, PATCH, DELETE on cookie-authenticated session.
	csrfCases := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/repos/alice/guarded/issues", map[string]any{"title": "csrf"}},
		{http.MethodPut, "/api/v1/repos/alice/guarded/star", nil},
		{http.MethodPatch, "/api/v1/user/profile", map[string]any{"display_name": "csrf"}},
		{http.MethodDelete, "/api/v1/repos/alice/guarded/star", nil},
	}
	for _, tc := range csrfCases {
		// Missing X-Gitly-CSRF header.
		resp, _ = alice.do(tc.method, tc.path, tc.body, map[string]string{"X-Gitly-CSRF": ""})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("CSRF missing header %s %s: expected 403, got %d", tc.method, tc.path, resp.StatusCode)
		}
		// Mismatched Origin header even with X-Gitly-CSRF: 1.
		resp, _ = alice.do(tc.method, tc.path, tc.body, map[string]string{"Origin": "https://evil.example.com"})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("CSRF bad Origin %s %s: expected 403, got %d", tc.method, tc.path, resp.StatusCode)
		}
		// Origin: null (sandboxed iframe).
		resp, _ = alice.do(tc.method, tc.path, tc.body, map[string]string{"Origin": "null"})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("CSRF null Origin %s %s: expected 403, got %d", tc.method, tc.path, resp.StatusCode)
		}
		// Mismatched Referer header.
		resp, _ = alice.do(tc.method, tc.path, tc.body, map[string]string{"Referer": "https://evil.example.com/attack"})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("CSRF bad Referer %s %s: expected 403, got %d", tc.method, tc.path, resp.StatusCode)
		}
	}

	// 2. Invite links work once, expire, and need a real ticket and a strong password.
	resp, data = boss.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"username": "carol", "email": "carol@example.com", "display_name": "Carol",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create carol invite: %d %s", resp.StatusCode, data)
	}
	carolID := int64(decodeMap(t, data)["user"].(map[string]any)["id"].(float64))
	carolInvite := env.linkToken("carol@example.com")

	carol := env.newClient()
	// A GET on the claim URL (a link scanner, a prefetch) does not spend the link.
	resp, _ = carol.do(http.MethodGet, "/api/v1/auth/setup/"+carolInvite+"/claim", nil, nil)
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("GET claim must not succeed, got %d", resp.StatusCode)
	}
	resp, _ = carol.do(http.MethodGet, "/api/v1/auth/setup/"+carolInvite, nil, nil)
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("GET setup must not succeed, got %d", resp.StatusCode)
	}
	carolTicket := carol.claimLink(carolInvite)

	// The raw invite token is not a ticket.
	resp, _ = carol.completeSetup(carolInvite, "StrongPassword123!")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("invite token used as ticket: expected 404, got %d", resp.StatusCode)
	}
	// Weak/short password rejected, and the ticket survives the rejection.
	resp, _ = carol.completeSetup(carolTicket, "short")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("weak password on setup: expected 400, got %d", resp.StatusCode)
	}
	resp, data = carol.completeSetup(carolTicket, "StrongPassword123!")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid setup: expected 200, got %d %s", resp.StatusCode, data)
	}
	// Reusing the ticket or the link MUST fail.
	resp, _ = carol.completeSetup(carolTicket, "AnotherPassword123!")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("reused ticket: expected 404, got %d", resp.StatusCode)
	}
	resp, _ = carol.do(http.MethodPost, "/api/v1/auth/setup/"+carolInvite+"/claim", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("reused invite claim: expected 404, got %d", resp.StatusCode)
	}
	// Expired invite token MUST fail.
	expPlain, expHash, err := auth.GenerateToken("gli_")
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	if _, err := env.store.CreateAuthToken(context.Background(), carolID, store.AuthTokenInvite, expHash, time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatalf("CreateAuthToken expired: %v", err)
	}
	resp, _ = carol.do(http.MethodPost, "/api/v1/auth/setup/"+expPlain+"/claim", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expired invite claim: expected 404, got %d", resp.StatusCode)
	}

	// 3. Disabled user immediate lockout across Session + PAT + Basic Auth + SSH.
	_, sshAddr := startTestSSHServer(t, env)
	bobPub, bobSigner := generateSSHKeyPair(t)

	// Bob creates a repo, a PAT, and registers an SSH key.
	resp, data = bob.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "bobwork", "is_private": true, "init_readme": true,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("bob create repo: %d %s", resp.StatusCode, data)
	}
	resp, data = bob.do(http.MethodPost, "/api/v1/user/tokens", map[string]any{
		"name": "bob-pat", "scopes": []string{"repo:read", "repo:write"},
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("bob create PAT: %d %s", resp.StatusCode, data)
	}
	bobPAT := decodeMap(t, data)["plaintext_token"].(string)

	resp, data = bob.do(http.MethodPost, "/api/v1/user/ssh-keys", map[string]string{
		"title": "bob-laptop", "public_key": bobPub,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("bob add ssh key: %d %s", resp.StatusCode, data)
	}

	bobPATClient := env.newClient()
	bobPATClient.bearer = bobPAT

	// Confirm all work before deactivation, and open a persistent SSH connection.
	if resp, _ := bob.do(http.MethodGet, "/api/v1/user/dashboard", nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("bob session before disable: %d", resp.StatusCode)
	}
	if resp, _ := bobPATClient.do(http.MethodGet, "/api/v1/user/dashboard", nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("bob PAT before disable: %d", resp.StatusCode)
	}
	existingSSH, err := ssh.Dial("tcp", sshAddr, &ssh.ClientConfig{
		User:            "git",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(bobSigner)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatalf("bob SSH before disable failed: %v", err)
	}
	defer existingSSH.Close()

	// Admin disables Bob.
	resp, data = boss.do(http.MethodPatch, fmt.Sprintf("/api/v1/admin/users/%d", bobID), map[string]any{
		"is_active": false,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable bob: %d %s", resp.StatusCode, data)
	}

	// Session cookie immediately rejected.
	if resp, _ := bob.do(http.MethodGet, "/api/v1/user/dashboard", nil, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("disabled bob session: expected 401, got %d", resp.StatusCode)
	}
	// Bearer PAT immediately rejected.
	if resp, _ := bobPATClient.do(http.MethodGet, "/api/v1/user/dashboard", nil, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("disabled bob PAT: expected 401, got %d", resp.StatusCode)
	}
	// Basic Auth (password and PAT) on Git Smart HTTP immediately rejected.
	for _, secret := range []string{"BobPass123!", bobPAT} {
		req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/bob/bobwork.git/info/refs?service=git-upload-pack", nil)
		req.SetBasicAuth("bob", secret)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("disabled bob basic auth: %v", err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("disabled bob git basic auth: expected 401, got %d", r.StatusCode)
		}
	}
	// New SSH connection with disabled Bob's key immediately rejected.
	if c, err := ssh.Dial("tcp", sshAddr, &ssh.ClientConfig{
		User:            "git",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(bobSigner)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	}); err == nil {
		_ = c.Close()
		t.Fatalf("expected disabled bob SSH login to fail!")
	}
	// Even an already-open multiplexed SSH connection must reject exec once disabled.
	if sess, err := existingSSH.NewSession(); err == nil {
		out, execErr := sess.CombinedOutput("git-upload-pack 'bob/bobwork.git'")
		_ = sess.Close()
		if execErr == nil {
			t.Fatalf("disabled bob pre-existing SSH exec succeeded unexpectedly: %s", string(out))
		}
	}

	// 4. Read-only PAT (repo:read) MUST be rejected on write API routes and git-receive-pack.
	resp, data = alice.do(http.MethodPost, "/api/v1/user/tokens", map[string]any{
		"name":   "ro-token",
		"scopes": []string{"repo:read"},
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create ro PAT: %d %s", resp.StatusCode, data)
	}
	roPAT := decodeMap(t, data)["plaintext_token"].(string)
	roClient := env.newClient()
	roClient.bearer = roPAT

	// Read works.
	if resp, _ := roClient.do(http.MethodGet, "/api/v1/repos/alice/guarded", nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("ro PAT read private repo: expected 200, got %d", resp.StatusCode)
	}

	// ALL mutating API routes MUST return 403 for repo:read PAT (including privilege escalation attempts!).
	writeAPICalls := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/repos", map[string]any{"name": "escalated"}},
		{http.MethodPatch, "/api/v1/repos/alice/guarded", map[string]any{"description": "hijacked"}},
		{http.MethodDelete, "/api/v1/repos/alice/guarded", nil},
		{http.MethodPost, "/api/v1/repos/alice/guarded/labels", map[string]any{"name": "pwn", "color": "ff0000"}},
		{http.MethodPost, "/api/v1/repos/alice/guarded/issues", map[string]any{"title": "ro-issue"}},
		{http.MethodPut, "/api/v1/repos/alice/guarded/star", nil},
		{http.MethodPost, "/api/v1/repos/alice/guarded/fork", nil},
		{http.MethodPost, "/api/v1/user/tokens", map[string]any{"name": "escalate", "scopes": []string{"repo:write"}}},
		{http.MethodPost, "/api/v1/user/ssh-keys", map[string]any{"title": "escalate", "public_key": bobPub}},
		{http.MethodPatch, "/api/v1/user/profile", map[string]any{"display_name": "pwn"}},
		{http.MethodPut, "/api/v1/user/pinned-repos", map[string]any{"repo_ids": []int64{}}},
		{http.MethodPut, "/api/v1/user/profile-readme", map[string]any{"readme": ""}},
	}
	for _, tc := range writeAPICalls {
		resp, body := roClient.do(tc.method, tc.path, tc.body, nil)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("ro PAT %s %s: expected 403, got %d (%s)", tc.method, tc.path, resp.StatusCode, string(body))
		}
	}
	// Attachment upload with ro PAT must return 403.
	resp, body := uploadRawFile(t, roClient, "/api/v1/repos/alice/guarded/attachments", "img.png", validPNGBytes())
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("ro PAT upload attachment: expected 403, got %d (%s)", resp.StatusCode, string(body))
	}

	// Git Smart HTTP git-receive-pack with ro PAT MUST return 403.
	req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/alice/guarded.git/info/refs?service=git-receive-pack", nil)
	req.SetBasicAuth("alice", roPAT)
	gitResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("ro PAT git-receive-pack: %v", err)
	}
	_ = gitResp.Body.Close()
	if gitResp.StatusCode != http.StatusForbidden {
		t.Fatalf("ro PAT git-receive-pack: expected 403, got %d", gitResp.StatusCode)
	}
}

func TestSecurityUploadsAttachmentsAndHeaders(t *testing.T) {
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")

	resp, data := boss.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "uploads", "is_private": false, "init_readme": false,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repo: %d %s", resp.StatusCode, data)
	}

	// Disguised HTML, JS, SVG with .png extension (and BOM/embedded markup in .txt) MUST be rejected.
	badUploads := []struct {
		name    string
		content []byte
	}{
		{"evil.png", []byte("<!DOCTYPE html><html><body><script>alert(1)</script></body></html>")},
		{"script.png", []byte("alert(1); console.log('pwn');")},
		{"vector.png", []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`)},
		{"bom-svg.png", append([]byte{0xef, 0xbb, 0xbf}, []byte(`<svg onload="alert(1)"></svg>`)...)},
		{"bom-svg.txt", append([]byte{0xef, 0xbb, 0xbf}, []byte(`<svg onload="alert(1)"></svg>`)...)},
		{"img-xss.txt", []byte(`hello <img src=x onerror=alert(1)>`)},
		{"raw.svg", []byte(`<svg><script>alert(1)</script></svg>`)},
		{"raw.html", []byte(`<h1>hello</h1>`)},
		{"raw.js", []byte(`console.log(1)`)},
	}
	for _, tc := range badUploads {
		resp, body := uploadRawFile(t, boss, "/api/v1/repos/boss/uploads/attachments", tc.name, tc.content)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("disguised upload %q: expected 400, got %d (%s)", tc.name, resp.StatusCode, string(body))
		}
	}

	// Oversized upload (>10MB) MUST be rejected with 413.
	oversized := make([]byte, (10<<20)+1024)
	copy(oversized, validPNGBytes())
	resp, body := uploadRawFile(t, boss, "/api/v1/repos/boss/uploads/attachments", "huge.png", oversized)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized upload: expected 413, got %d (%s)", resp.StatusCode, string(body))
	}

	// Valid PNG upload succeeds and download sets strict security headers.
	resp, data = uploadRawFile(t, boss, "/api/v1/repos/boss/uploads/attachments", "valid.png", validPNGBytes())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("valid PNG upload: expected 201, got %d (%s)", resp.StatusCode, string(data))
	}
	var attResp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &attResp); err != nil {
		t.Fatalf("unmarshal attachment resp: %v", err)
	}

	resp, dlBody := boss.do(http.MethodGet, "/api/v1/attachments/"+attResp.ID, nil, nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(dlBody, validPNGBytes()) {
		t.Fatalf("download valid PNG failed: %d", resp.StatusCode)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("attachment X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := resp.Header.Get("Content-Security-Policy"); got != "sandbox" {
		t.Fatalf("attachment Content-Security-Policy = %q, want sandbox", got)
	}
}

func TestSecurityPermissionsAtRestAndSafeDefaults(t *testing.T) {
	// 1. Default bind addresses must be 127.0.0.1 (never 0.0.0.0).
	defaults := config.LoadFromEnv(func(string) string { return "" })
	if !strings.HasPrefix(defaults.HTTPAddr, "127.0.0.1:") {
		t.Fatalf("default HTTPAddr = %q, must bind to 127.0.0.1", defaults.HTTPAddr)
	}
	if !strings.HasPrefix(defaults.SSHAddr, "127.0.0.1:") {
		t.Fatalf("default SSHAddr = %q, must bind to 127.0.0.1", defaults.SSHAddr)
	}

	// 2. Verify restrictive permissions on data dirs (0700), DB (0600), SSH host key (0600), and attachments (0600).
	env := newTestEnv(t)
	env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")

	_, _ = startTestSSHServer(t, env)

	resp, data := boss.do(http.MethodPost, "/api/v1/repos", map[string]any{
		"name": "perms", "is_private": true,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create repo: %d %s", resp.StatusCode, data)
	}
	resp, data = uploadRawFile(t, boss, "/api/v1/repos/boss/perms/attachments", "secret.png", validPNGBytes())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload attachment: %d %s", resp.StatusCode, data)
	}
	attID := decodeMap(t, data)["id"].(string)

	for _, dir := range []string{env.cfg.DataDir, env.cfg.ReposDir(), env.cfg.AttachmentsDir()} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat dir %s: %v", dir, err)
		}
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Fatalf("dir %s perm = %04o, want 0700", dir, perm)
		}
	}

	for _, fpath := range []string{
		env.cfg.DBPath(),
		env.cfg.SSHHostKeyPath(),
		filepath.Join(env.cfg.AttachmentsDir(), attID),
	} {
		info, err := os.Stat(fpath)
		if err != nil {
			t.Fatalf("stat file %s: %v", fpath, err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("file %s perm = %04o, want 0600", fpath, perm)
		}
	}
}

func TestSecurityPRReviewersAndApprovalBypassPermissions(t *testing.T) {
	f := newApprovalFixture(t, true, 2)
	resp, data := f.patchRepo(t, "olivia", map[string]any{"require_approvals": true, "required_approval_pct": 100})
	expectStatus(t, "enable approvals", resp, data, http.StatusOK, "")
	pr := f.openPR(t, "alice", "feat1", "Private work")
	path := fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/%d/reviewers", pr)

	// Who may change the reviewer list.
	resp, data = f.setReviewers(t, "alice", pr, "wanda")
	expectStatus(t, "author without write access", resp, data, http.StatusForbidden, "repository write permission required")
	resp, data = f.setReviewers(t, "olivia", pr, "wanda")
	expectStatus(t, "owner", resp, data, http.StatusOK, "")
	resp, data = f.setReviewers(t, "rita", pr, "wanda", "wes")
	expectStatus(t, "unrelated read collaborator", resp, data, http.StatusForbidden, "")
	resp, data = f.setReviewers(t, "eve", pr, "wanda")
	expectStatus(t, "non-reader on private repo", resp, data, http.StatusNotFound, "not found")
	resp, data = f.setReviewers(t, "boss", pr, "wanda")
	expectStatus(t, "non-collaborator site admin on private repo", resp, data, http.StatusNotFound, "not found")
	resp, data = f.env.newClient().do(http.MethodPut, path, map[string]any{"user_ids": []int64{f.ids["wanda"]}}, nil)
	expectStatus(t, "anonymous on private repo", resp, data, http.StatusNotFound, "not found")

	// Read-only PAT of a writer cannot change reviewers.
	resp, data = f.clients["wanda"].do(http.MethodPost, "/api/v1/user/tokens", map[string]any{"name": "ro", "scopes": []string{"repo:read"}}, nil)
	expectStatus(t, "create ro PAT", resp, data, http.StatusCreated, "")
	ro := f.env.newClient()
	ro.bearer = decodeMap(t, data)["plaintext_token"].(string)
	resp, data = ro.do(http.MethodPut, path, map[string]any{"user_ids": []int64{f.ids["wes"]}}, nil)
	expectStatus(t, "read-only PAT", resp, data, http.StatusForbidden, "")

	// Hostile reviewer IDs are rejected and leave the list unchanged.
	for _, ids := range [][]int64{
		{f.ids["eve"]},       // no access
		{f.ids["boss"]},      // site admin, not a collaborator
		{f.ids["rita"]},      // read collaborator
		{f.ids["alice"]},     // author while author review is off
		{999999},             // no such user
		{f.ids["wanda"], -1}, // invalid ID mixed with a valid one
	} {
		resp, data = f.clients["olivia"].do(http.MethodPut, path, map[string]any{"user_ids": ids}, nil)
		expectStatus(t, fmt.Sprintf("hostile ids %v", ids), resp, data, http.StatusBadRequest, "")
	}
	if got := f.getPull(t, pr)["reviewers"].([]any); len(got) != 1 || got[0].(map[string]any)["user"].(map[string]any)["username"] != "wanda" {
		t.Fatalf("reviewers changed by a rejected request: %v", got)
	}

	// The PR author is never requestable, even a writer and even when the
	// owner allows author review.
	wesPR := f.openPR(t, "wes", "feat2", "Writer work")
	resp, data = f.setReviewers(t, "wes", wesPR, "wes")
	expectStatus(t, "writer author self-request while off", resp, data, http.StatusBadRequest, reviewerRuleMsg)
	resp, data = f.patchRepo(t, "olivia", map[string]any{"allow_author_review": true})
	expectStatus(t, "allow author review", resp, data, http.StatusOK, "")
	resp, data = f.setReviewers(t, "wes", wesPR, "wes")
	expectStatus(t, "writer author self-request when allowed", resp, data, http.StatusBadRequest, reviewerRuleMsg)
	resp, data = f.setReviewers(t, "olivia", pr, "wanda", "alice")
	expectStatus(t, "read-only author requested", resp, data, http.StatusBadRequest, reviewerRuleMsg)

	// Non-readers learn nothing from reviews or merges either.
	resp, data = f.review(t, "eve", pr, "approved")
	expectStatus(t, "non-reader approves", resp, data, http.StatusNotFound, "not found")
	resp, data = f.merge(t, "eve", pr, true)
	expectStatus(t, "non-reader bypass", resp, data, http.StatusNotFound, "not found")
	resp, data = f.merge(t, "boss", pr, true)
	expectStatus(t, "site admin bypass", resp, data, http.StatusNotFound, "not found")
	resp, data = f.merge(t, "rita", pr, true)
	expectStatus(t, "reader bypass", resp, data, http.StatusForbidden, "repository write permission required")
	resp, data = f.merge(t, "wes", pr, true)
	expectStatus(t, "write collaborator bypass", resp, data, http.StatusForbidden, "only the repository owner can bypass required approvals")
	if f.getPull(t, pr)["state"] != "open" {
		t.Fatal("PR must stay open after refused merges")
	}

	// A closed PR cannot get new reviewers.
	resp, data = f.clients["alice"].do(http.MethodPatch, fmt.Sprintf("/api/v1/repos/olivia/proj/pulls/%d", pr), map[string]any{"state": "closed"}, nil)
	expectStatus(t, "close PR", resp, data, http.StatusOK, "")
	resp, data = f.setReviewers(t, "olivia", pr, "wes")
	expectStatus(t, "reviewers on closed PR", resp, data, http.StatusConflict, "pull request is not open")
}

// A PR author without write access must not drop a reviewer whose approval or
// change request already counts toward the approval gate.
func TestSecurityPRReviewerRemovalAfterVerdictNeedsWrite(t *testing.T) {
	f := newApprovalFixture(t, true, 1)
	resp, data := f.patchRepo(t, "olivia", map[string]any{"require_approvals": true, "required_approval_pct": 100})
	expectStatus(t, "enable approvals", resp, data, http.StatusOK, "")
	pr := f.openPR(t, "alice", "feat1", "Private work")
	resp, data = f.setReviewers(t, "olivia", pr, "wanda", "wes", "olivia")
	expectStatus(t, "owner requests reviewers", resp, data, http.StatusOK, "")
	resp, data = f.review(t, "wanda", pr, "approved")
	expectStatus(t, "wanda approves", resp, data, http.StatusCreated, "")
	resp, data = f.review(t, "wes", pr, "changes_requested")
	expectStatus(t, "wes requests changes", resp, data, http.StatusCreated, "")

	const msg = "repository write permission required"
	resp, data = f.setReviewers(t, "alice", pr, "wanda", "olivia")
	expectStatus(t, "author removes changes_requested reviewer", resp, data, http.StatusForbidden, msg)
	resp, data = f.setReviewers(t, "alice", pr, "wes", "olivia")
	expectStatus(t, "author removes approved reviewer", resp, data, http.StatusForbidden, msg)
	if names := reviewerNames(f.getPull(t, pr)); len(names) != 3 || !names["wanda"] || !names["wes"] {
		t.Fatalf("refused removal changed the reviewer list: %v", names)
	}

	// The author cannot remove a pending reviewer either. Only writers may
	// change the list.
	resp, data = f.setReviewers(t, "alice", pr, "wanda", "wes")
	expectStatus(t, "author removes pending reviewer", resp, data, http.StatusForbidden, msg)

	// A writer may remove a reviewer who requested changes.
	resp, data = f.setReviewers(t, "wanda", pr, "wanda")
	expectStatus(t, "writer removes changes_requested reviewer", resp, data, http.StatusOK, "")
	if names := reviewerNames(f.getPull(t, pr)); len(names) != 1 || !names["wanda"] {
		t.Fatalf("reviewers after writer removal: %v", names)
	}

	// Non-readers still get 404, not the 403 above.
	resp, data = f.setReviewers(t, "eve", pr)
	expectStatus(t, "non-reader on private repo", resp, data, http.StatusNotFound, "not found")
}
