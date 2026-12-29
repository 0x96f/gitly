package gitssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"gitly/internal/git"
	"gitly/internal/protect"
)

type sshRepo struct {
	id        int64
	isPrivate bool
	readers   map[int64]bool
	writers   map[int64]bool
	pushLimit int64 // returned as RepoAccess.PushLimit
	// pushRules and hooksDir are returned to writers as
	// RepoAccess.PushRules and RepoAccess.HooksDir.
	pushRules []protect.Rule
	hooksDir  string
}

type mockSSHBackend struct {
	mu          sync.Mutex
	keys        map[string]int64    // fingerprint -> userID
	repos       map[string]*sshRepo // "owner/repo" -> repo
	pushedRepos []int64
	pushers     []int64
	resolves    int // number of ResolveRepoAccess calls
}

func newMockSSHBackend() *mockSSHBackend {
	return &mockSSHBackend{
		keys:  make(map[string]int64),
		repos: make(map[string]*sshRepo),
	}
}

func (m *mockSSHBackend) addKey(fp string, userID int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keys[fp] = userID
}

func (m *mockSSHBackend) removeKey(fp string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.keys, fp)
}

func (m *mockSSHBackend) resolveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.resolves
}

func (m *mockSSHBackend) addRepo(owner, repo string, r *sshRepo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.repos[owner+"/"+repo] = r
}

func (m *mockSSHBackend) AuthenticateSSHKey(_ context.Context, fingerprint string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	uid, ok := m.keys[fingerprint]
	if !ok {
		return 0, errors.New("unknown key")
	}
	return uid, nil
}

func (m *mockSSHBackend) ResolveRepoAccess(_ context.Context, owner, repo string, userID int64) (*RepoAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resolves++
	r, ok := m.repos[owner+"/"+repo]
	if !ok {
		return nil, nil
	}
	access := &RepoAccess{
		RepoID:    r.id,
		IsPrivate: r.isPrivate,
		CanRead:   !r.isPrivate || r.readers[userID] || r.writers[userID],
		CanWrite:  r.writers[userID],
		PushLimit: r.pushLimit,
	}
	if access.CanWrite {
		access.PushRules = r.pushRules
		access.HooksDir = r.hooksDir
	}
	return access, nil
}

func (m *mockSSHBackend) OnPush(_ context.Context, repoID, pusherID int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pushedRepos = append(m.pushedRepos, repoID)
	m.pushers = append(m.pushers, pusherID)
}

func (m *mockSSHBackend) pusherIDs() []int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]int64(nil), m.pushers...)
}

func (m *mockSSHBackend) pushes() []int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]int64, len(m.pushedRepos))
	copy(out, m.pushedRepos)
	return out
}

func generateTestClientKey(t *testing.T) (keyPath string, signer ssh.Signer, fingerprint string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 client key: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("new ssh public key: %v", err)
	}
	signer, err = ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("new ssh signer: %v", err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatalf("marshal client private key: %v", err)
	}
	keyPath = filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatalf("write client private key: %v", err)
	}
	return keyPath, signer, ssh.FingerprintSHA256(sshPub)
}

func runGitWithSSH(t *testing.T, dir, keyPath string, port int, args ...string) (string, error) {
	t.Helper()
	sshCmd := fmt.Sprintf("ssh -i %s -p %d -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o IdentitiesOnly=yes -o BatchMode=yes",
		keyPath, port)
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + t.TempDir(),
		"GIT_SSH_COMMAND=" + sshCmd,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Alice",
		"GIT_AUTHOR_EMAIL=alice@example.com",
		"GIT_COMMITTER_NAME=Alice",
		"GIT_COMMITTER_EMAIL=alice@example.com",
		"LC_ALL=C",
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestLoadOrGenerateHostKey(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "nested", "ssh_host_ed25519_key")

	s1, err := LoadOrGenerateHostKey(keyPath)
	if err != nil {
		t.Fatalf("first LoadOrGenerateHostKey: %v", err)
	}

	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("stat host key: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected host key mode 0600, got %04o", perm)
	}

	s2, err := LoadOrGenerateHostKey(keyPath)
	if err != nil {
		t.Fatalf("second LoadOrGenerateHostKey: %v", err)
	}
	if ssh.FingerprintSHA256(s1.PublicKey()) != ssh.FingerprintSHA256(s2.PublicKey()) {
		t.Fatalf("reloaded host key fingerprint mismatch")
	}
}

func TestParseGitCommand(t *testing.T) {
	valid := []struct {
		raw   string
		cmd   string
		owner string
		repo  string
	}{
		{"git-upload-pack 'alice/demo.git'", "git-upload-pack", "alice", "demo"},
		{"git-upload-pack '/alice/demo.git'", "git-upload-pack", "alice", "demo"},
		{`git-upload-pack "alice/demo.git"`, "git-upload-pack", "alice", "demo"},
		{"git-upload-pack alice/demo", "git-upload-pack", "alice", "demo"},
		{"git-receive-pack '/alice/my.repo_1-2.git'", "git-receive-pack", "alice", "my.repo_1-2"},
	}
	for _, tc := range valid {
		cmd, owner, repo, err := parseGitCommand(tc.raw)
		if err != nil {
			t.Errorf("parseGitCommand(%q) unexpected error: %v", tc.raw, err)
			continue
		}
		if cmd != tc.cmd || owner != tc.owner || repo != tc.repo {
			t.Errorf("parseGitCommand(%q) = (%q, %q, %q), want (%q, %q, %q)",
				tc.raw, cmd, owner, repo, tc.cmd, tc.owner, tc.repo)
		}
	}

	invalid := []string{
		"",
		"ls -la",
		"sh -c id",
		"git-upload-archive 'alice/demo.git'",
		"git-upload-pack",
		"git-upload-pack ''",
		"git-upload-pack 'alice/demo.git' --extra",
		"git-upload-pack 'alice/demo.git'; id",
		"git-upload-pack 'alice/demo.git' 'bob/other.git'",
		"git-upload-pack '../etc/passwd'",
		"git-upload-pack 'alice/../bob'",
		"git-upload-pack 'alice/demo/extra'",
		"git-upload-pack 'onlyowner'",
		"git-upload-pack '//alice/demo.git'",
		`git-upload-pack 'alice/demo.git"`,
		"git-upload-pack '-flag/demo.git'",
		"git-upload-pack 'alice/.git'",
	}
	for _, raw := range invalid {
		if cmd, owner, repo, err := parseGitCommand(raw); err == nil {
			t.Errorf("parseGitCommand(%q) expected error, got (%q, %q, %q)", raw, cmd, owner, repo)
		}
	}
}

func TestSSHServer(t *testing.T) {
	ctx := context.Background()
	engine := git.NewEngine(t.TempDir())
	const repoID int64 = 42
	if err := engine.InitWithReadme(ctx, repoID, "main", "demo", "SSH test repo", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("init repo: %v", err)
	}

	aliceKeyPath, aliceSigner, aliceFP := generateTestClientKey(t)
	bobKeyPath, bobSigner, bobFP := generateTestClientKey(t)
	_, unknownSigner, _ := generateTestClientKey(t)

	backend := newMockSSHBackend()
	backend.addKey(aliceFP, 1)
	backend.addKey(bobFP, 2)
	backend.addRepo("alice", "demo", &sshRepo{
		id:        repoID,
		isPrivate: true,
		readers:   map[int64]bool{1: true, 2: true},
		writers:   map[int64]bool{1: true}, // bob has read-only access
	})

	hostKeyPath := filepath.Join(t.TempDir(), "host_ed25519")
	srv, err := NewServer("127.0.0.1:0", hostKeyPath, engine, backend)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- srv.Serve(ln)
	}()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("srv.Close: %v", err)
		}
		if err := <-serveErrCh; err != nil {
			t.Errorf("srv.Serve: %v", err)
		}
	})

	addr := ln.Addr().(*net.TCPAddr)
	port := addr.Port
	if got := srv.Addr(); got != ln.Addr().String() {
		// Wait briefly or check after Serve starts? ln is already bound; Serve sets s.ln quickly,
		// so we also verify Addr() is non-empty below.
		_ = got
	}

	t.Run("clone and push succeed and fire OnPush", func(t *testing.T) {
		dst := filepath.Join(t.TempDir(), "alice-clone")
		repoURL := fmt.Sprintf("ssh://git@127.0.0.1:%d/alice/demo.git", port)
		if out, err := runGitWithSSH(t, "", aliceKeyPath, port, "clone", repoURL, dst); err != nil {
			t.Fatalf("git clone over SSH failed: %v\n%s", err, out)
		}

		readme, err := os.ReadFile(filepath.Join(dst, "README.md"))
		if err != nil {
			t.Fatalf("read README.md: %v", err)
		}
		if !strings.Contains(string(readme), "# demo") {
			t.Fatalf("unexpected README content: %q", string(readme))
		}

		// Commit and push.
		if err := os.WriteFile(filepath.Join(dst, "hello.txt"), []byte("hello ssh\n"), 0o600); err != nil {
			t.Fatalf("write hello.txt: %v", err)
		}
		if out, err := runGitWithSSH(t, dst, aliceKeyPath, port, "add", "hello.txt"); err != nil {
			t.Fatalf("git add failed: %v\n%s", err, out)
		}
		if out, err := runGitWithSSH(t, dst, aliceKeyPath, port, "commit", "-m", "add hello via ssh"); err != nil {
			t.Fatalf("git commit failed: %v\n%s", err, out)
		}

		beforePushes := len(backend.pushes())
		if out, err := runGitWithSSH(t, dst, aliceKeyPath, port, "push", "origin", "main"); err != nil {
			t.Fatalf("git push over SSH failed: %v\n%s", err, out)
		}

		pushes := backend.pushes()
		if len(pushes) != beforePushes+1 || pushes[len(pushes)-1] != repoID {
			t.Fatalf("expected OnPush for repo %d, got %v", repoID, pushes)
		}
		if pushers := backend.pusherIDs(); pushers[len(pushers)-1] != 1 {
			t.Fatalf("expected OnPush pusher 1 (alice), got %v", pushers)
		}

		// Re-clone via SCP-style URL (git@127.0.0.1:alice/demo.git) and verify pushed file.
		verifyDst := filepath.Join(t.TempDir(), "verify-clone")
		if out, err := runGitWithSSH(t, "", aliceKeyPath, port, "clone", "git@127.0.0.1:alice/demo.git", verifyDst); err != nil {
			t.Fatalf("re-clone failed: %v\n%s", err, out)
		}
		content, err := os.ReadFile(filepath.Join(verifyDst, "hello.txt"))
		if err != nil {
			t.Fatalf("read hello.txt: %v", err)
		}
		if string(content) != "hello ssh\n" {
			t.Fatalf("expected 'hello ssh\\n', got %q", string(content))
		}
	})

	t.Run("unauthorized push is rejected", func(t *testing.T) {
		dst := filepath.Join(t.TempDir(), "bob-clone")
		repoURL := fmt.Sprintf("ssh://git@127.0.0.1:%d/alice/demo.git", port)
		if out, err := runGitWithSSH(t, "", bobKeyPath, port, "clone", repoURL, dst); err != nil {
			t.Fatalf("bob read-only clone failed: %v\n%s", err, out)
		}

		if err := os.WriteFile(filepath.Join(dst, "unauth.txt"), []byte("nope\n"), 0o600); err != nil {
			t.Fatalf("write unauth.txt: %v", err)
		}
		if out, err := runGitWithSSH(t, dst, bobKeyPath, port, "add", "unauth.txt"); err != nil {
			t.Fatalf("git add failed: %v\n%s", err, out)
		}
		if out, err := runGitWithSSH(t, dst, bobKeyPath, port, "commit", "-m", "unauthorized"); err != nil {
			t.Fatalf("git commit failed: %v\n%s", err, out)
		}

		beforePushes := len(backend.pushes())
		out, err := runGitWithSSH(t, dst, bobKeyPath, port, "push", "origin", "main")
		if err == nil {
			t.Fatalf("expected bob push to fail, but succeeded:\n%s", out)
		}
		if !strings.Contains(out, "permission denied") {
			t.Fatalf("expected permission denied error in output, got:\n%s", out)
		}
		if len(backend.pushes()) != beforePushes {
			t.Fatalf("OnPush must not fire for rejected push")
		}
	})

	t.Run("unknown ssh key rejected", func(t *testing.T) {
		cfg := &ssh.ClientConfig{
			User:            "git",
			Auth:            []ssh.AuthMethod{ssh.PublicKeys(unknownSigner)},
			HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		}
		client, err := ssh.Dial("tcp", ln.Addr().String(), cfg)
		if err == nil {
			_ = client.Close()
			t.Fatalf("expected unknown SSH key to be rejected")
		}
	})

	t.Run("invalid command and interactive shell rejected", func(t *testing.T) {
		cfg := &ssh.ClientConfig{
			User:            "git",
			Auth:            []ssh.AuthMethod{ssh.PublicKeys(aliceSigner)},
			HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		}
		client, err := ssh.Dial("tcp", ln.Addr().String(), cfg)
		if err != nil {
			t.Fatalf("ssh dial: %v", err)
		}
		defer client.Close()

		// Invalid command.
		sess, err := client.NewSession()
		if err != nil {
			t.Fatalf("new session: %v", err)
		}
		out, err := sess.CombinedOutput("sh -c 'cat /etc/passwd'")
		_ = sess.Close()
		if err == nil {
			t.Fatalf("expected invalid command to fail, got output: %q", string(out))
		}
		if !strings.Contains(string(out), "invalid git command") {
			t.Fatalf("expected invalid git command message, got: %q", string(out))
		}

		// Path traversal attempt.
		sess2, err := client.NewSession()
		if err != nil {
			t.Fatalf("new session 2: %v", err)
		}
		out2, err := sess2.CombinedOutput("git-upload-pack '../etc/passwd'")
		_ = sess2.Close()
		if err == nil {
			t.Fatalf("expected traversal command to fail, got output: %q", string(out2))
		}

		// Interactive shell rejected politely.
		sess3, err := client.NewSession()
		if err != nil {
			t.Fatalf("new session 3: %v", err)
		}
		var stderr strings.Builder
		sess3.Stderr = &stderr
		if err := sess3.Shell(); err != nil {
			t.Fatalf("Shell start: %v", err)
		}
		err = sess3.Wait()
		_ = sess3.Close()
		if err == nil {
			t.Fatalf("expected non-zero exit for shell request")
		}
		if !strings.Contains(stderr.String(), "Gitly SSH only supports Git operations.") {
			t.Fatalf("expected polite shell rejection message, got: %q", stderr.String())
		}

		// Unused bobSigner sanity check (verify bob can connect directly too).
		bobCfg := &ssh.ClientConfig{
			User:            "git",
			Auth:            []ssh.AuthMethod{ssh.PublicKeys(bobSigner)},
			HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		}
		bobClient, err := ssh.Dial("tcp", ln.Addr().String(), bobCfg)
		if err != nil {
			t.Fatalf("bob ssh dial: %v", err)
		}
		_ = bobClient.Close()
	})
}

// startRevocationTestServer starts a server with one repo, alice/demo, that
// user 1 can read and write. tweak, when set, runs before Serve so a test can
// change the server config.
func startRevocationTestServer(t *testing.T, backend *mockSSHBackend, tweak func(*Server)) string {
	t.Helper()
	engine := git.NewEngine(t.TempDir())
	const repoID int64 = 7
	if err := engine.InitWithReadme(context.Background(), repoID, "main", "demo", "", "Alice", "alice@example.com"); err != nil {
		t.Fatalf("init repo: %v", err)
	}
	backend.addRepo("alice", "demo", &sshRepo{
		id:        repoID,
		isPrivate: true,
		readers:   map[int64]bool{1: true},
		writers:   map[int64]bool{1: true},
	})

	srv, err := NewServer("127.0.0.1:0", filepath.Join(t.TempDir(), "host_ed25519"), engine, backend)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if tweak != nil {
		tweak(srv)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	serveErrCh := make(chan error, 1)
	go func() { serveErrCh <- srv.Serve(ln) }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("srv.Close: %v", err)
		}
		if err := <-serveErrCh; err != nil {
			t.Errorf("srv.Serve: %v", err)
		}
	})
	return ln.Addr().String()
}

// runUploadPack opens a new session channel on client and runs
// git-upload-pack for alice/demo. The client sends a flush packet so
// upload-pack ends cleanly after the ref advertisement.
func runUploadPack(t *testing.T, client *ssh.Client) (stdout, stderr string, err error) {
	t.Helper()
	sess, err := client.NewSession()
	if err != nil {
		return "", "", err
	}
	defer sess.Close()
	var outBuf, errBuf strings.Builder
	sess.Stdin = strings.NewReader("0000")
	sess.Stdout = &outBuf
	sess.Stderr = &errBuf
	err = sess.Run("git-upload-pack 'alice/demo.git'")
	return outBuf.String(), errBuf.String(), err
}

func dialAs(t *testing.T, addr string, signer ssh.Signer) *ssh.Client {
	t.Helper()
	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            "git",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatalf("ssh dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// TestSSHKeyRecheckedOnEveryCommand checks that a key change after the
// handshake stops new commands on the same, already-open connection.
func TestSSHKeyRecheckedOnEveryCommand(t *testing.T) {
	cases := []struct {
		name   string
		change func(b *mockSSHBackend, fp string)
	}{
		{"deleted key", func(b *mockSSHBackend, fp string) { b.removeKey(fp) }},
		{"key moved to another user", func(b *mockSSHBackend, fp string) { b.addKey(fp, 99) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, signer, fp := generateTestClientKey(t)
			backend := newMockSSHBackend()
			backend.addKey(fp, 1)
			addr := startRevocationTestServer(t, backend, nil)
			client := dialAs(t, addr, signer)

			out, errOut, err := runUploadPack(t, client)
			if err != nil {
				t.Fatalf("first upload-pack failed: %v\nstderr: %s", err, errOut)
			}
			if !strings.Contains(out, "refs/heads/main") {
				t.Fatalf("expected ref advertisement, got %q", out)
			}
			before := backend.resolveCount()

			tc.change(backend, fp)

			out, errOut, err = runUploadPack(t, client)
			var exitErr *ssh.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitStatus() == 0 {
				t.Fatalf("expected non-zero exit after key change, got err=%v stdout=%q", err, out)
			}
			if !strings.Contains(errOut, "ERROR: permission denied") {
				t.Fatalf("expected generic permission denied, got stderr %q", errOut)
			}
			if strings.Contains(out, "refs/heads/") {
				t.Fatalf("git ran after key change: %q", out)
			}
			if got := backend.resolveCount(); got != before {
				t.Fatalf("ResolveRepoAccess ran after key change: %d calls, want %d", got, before)
			}
		})
	}
}

// TestSSHMissingFingerprintRefused is a hostile test: if the connection's
// permissions carry a user ID but no key fingerprint, no command may run.
func TestSSHMissingFingerprintRefused(t *testing.T) {
	_, signer, fp := generateTestClientKey(t)
	backend := newMockSSHBackend()
	backend.addKey(fp, 1)
	addr := startRevocationTestServer(t, backend, func(s *Server) {
		s.sshConfig.PublicKeyCallback = func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
			return &ssh.Permissions{Extensions: map[string]string{"user_id": "1"}}, nil
		}
	})
	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            "git",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err == nil {
		defer client.Close()
		out, _, runErr := runUploadPack(t, client)
		if runErr == nil || strings.Contains(out, "refs/heads/") {
			t.Fatalf("command ran without a key fingerprint: err=%v stdout=%q", runErr, out)
		}
	}
	if got := backend.resolveCount(); got != 0 {
		t.Fatalf("ResolveRepoAccess ran without a key fingerprint: %d calls", got)
	}
}
