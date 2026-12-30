package api_test

import (
	"context"
	"crypto/rand"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gitly/internal/config"
	"gitly/internal/githttp"
)

const (
	testMaxRepoSize = 256 << 10 // 256 KiB
	testRepoQuota   = 1 << 20   // 1 MiB
)

// limitsEnv is a test server with small repository size limits. boss owns
// "app" (with a README, cloned into dir) and "other".
type limitsEnv struct {
	env     *testEnv
	boss    *apiClient
	bossID  int64
	appID   int64
	otherID int64
	dir     string
}

func newLimitsEnv(t *testing.T, maxRepoSize, repoQuota int64) *limitsEnv {
	t.Helper()
	env := newTestEnvCfg(t, true, func(c *config.Config) {
		c.MaxRepoSize = maxRepoSize
		c.RepoQuota = repoQuota
	})
	bossUser := env.createAdmin("boss", "boss@example.com", "AdminPass123!")
	boss := env.newClient()
	boss.loginAdmin("boss", "AdminPass123!")
	appID := createRepoForPush(t, env, boss, "app", true)
	otherID := createRepoForPush(t, env, boss, "other", false)

	dir := filepath.Join(t.TempDir(), "app")
	runGitCmd(t, filepath.Dir(dir), "clone", gitURL(env, "boss", boss.gitToken(), "boss/app"), "app")
	return &limitsEnv{env: env, boss: boss, bossID: bossUser.ID, appID: appID, otherID: otherID, dir: dir}
}

func gitURL(env *testEnv, user, password, repo string) string {
	return strings.Replace(env.srv.URL, "http://", "http://"+user+":"+password+"@", 1) + "/" + repo + ".git"
}

// tryGit runs git like runGitCmd but returns the error instead of failing.
func tryGit(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.com",
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// commitFile writes name with size bytes of random data (which does not
// compress) or small text when size is 0, and commits it.
func commitFile(t *testing.T, dir, name string, size int) {
	t.Helper()
	data := []byte("small change " + name + "\n")
	if size > 0 {
		data = make([]byte, size)
		if _, err := rand.Read(data); err != nil {
			t.Fatalf("rand: %v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	runGitCmd(t, dir, "add", name)
	runGitCmd(t, dir, "commit", "-m", "Add "+name)
}

func (l *limitsEnv) ref(t *testing.T, branch string) string {
	t.Helper()
	sha, err := l.env.engine.ResolveRef(context.Background(), l.appID, "refs/heads/"+branch)
	if err != nil {
		return ""
	}
	return sha
}

// A push whose pack would take the repo over MaxRepoSize is refused and no
// ref moves. A small push under the limit works, and OnPush records the new
// size.
func TestPushOverMaxRepoSizeIsRejected(t *testing.T) {
	l := newLimitsEnv(t, testMaxRepoSize, 0)
	ctx := context.Background()
	mainBefore := l.ref(t, "main")

	commitFile(t, l.dir, "big.bin", 2*testMaxRepoSize)
	if out, err := tryGit(t, l.dir, "push", "origin", "main"); err == nil {
		t.Fatalf("push over the repo size limit succeeded:\n%s", out)
	}
	if got := l.ref(t, "main"); got != mainBefore {
		t.Fatalf("main moved to %s after a refused push", got)
	}

	runGitCmd(t, l.dir, "reset", "--hard", "HEAD~1")
	if err := l.env.store.SetRepoDiskSize(ctx, l.appID, 0); err != nil {
		t.Fatalf("SetRepoDiskSize: %v", err)
	}
	commitFile(t, l.dir, "small.txt", 0)
	runGitCmd(t, l.dir, "push", "origin", "main")
	if got := l.ref(t, "main"); got == mainBefore {
		t.Fatalf("small push did not move main")
	}

	want, err := l.env.engine.RepoSize(ctx, l.appID)
	if err != nil {
		t.Fatalf("RepoSize: %v", err)
	}
	if got, err := l.env.store.RepoDiskSize(ctx, l.appID); err != nil || got != want || got == 0 {
		t.Fatalf("disk_size after push = %d, %v; want %d", got, err, want)
	}
}

// When the owner's other repos use up the quota, a push with new objects is
// refused, but a push that only deletes a branch still works.
func TestPushOverRepoQuotaIsRejectedButDeleteWorks(t *testing.T) {
	l := newLimitsEnv(t, 0, testRepoQuota)
	ctx := context.Background()

	runGitCmd(t, l.dir, "checkout", "-b", "feat")
	commitFile(t, l.dir, "feat.txt", 0)
	runGitCmd(t, l.dir, "push", "origin", "feat")
	featSHA := l.ref(t, "feat")
	if featSHA == "" {
		t.Fatalf("feat not pushed")
	}

	if err := l.env.store.SetRepoDiskSize(ctx, l.otherID, testRepoQuota); err != nil {
		t.Fatalf("SetRepoDiskSize: %v", err)
	}
	commitFile(t, l.dir, "more.txt", 0)
	if out, err := tryGit(t, l.dir, "push", "origin", "feat"); err == nil {
		t.Fatalf("push over the repo quota succeeded:\n%s", out)
	}
	if got := l.ref(t, "feat"); got != featSHA {
		t.Fatalf("feat moved to %s after a refused push", got)
	}

	runGitCmd(t, l.dir, "push", "origin", ":feat")
	if got := l.ref(t, "feat"); got != "" {
		t.Fatalf("feat still exists after a delete push: %s", got)
	}
}

// A collaborator's push counts against the repo owner's quota, not the
// collaborator's.
func TestCollaboratorPushCountsAgainstOwnerQuota(t *testing.T) {
	l := newLimitsEnv(t, 0, testRepoQuota)
	ctx := context.Background()
	createUserViaAdmin(t, l.boss, "alice", "alice@example.com", "AlicePass123!", "user")
	resp, data := l.boss.do(http.MethodPost, "/api/v1/repos/boss/app/collaborators",
		map[string]string{"username": "alice", "permission": "write"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add collaborator: %d %s", resp.StatusCode, data)
	}
	runGitCmd(t, l.dir, "remote", "set-url", "origin", gitURL(l.env, "alice", "AlicePass123!", "boss/app"))

	// Under the owner's quota, alice can push.
	commitFile(t, l.dir, "one.txt", 0)
	runGitCmd(t, l.dir, "push", "origin", "main")
	mainBefore := l.ref(t, "main")

	// Once the owner's other repos fill the quota, alice cannot.
	if err := l.env.store.SetRepoDiskSize(ctx, l.otherID, testRepoQuota); err != nil {
		t.Fatalf("SetRepoDiskSize: %v", err)
	}
	commitFile(t, l.dir, "two.txt", 0)
	if out, err := tryGit(t, l.dir, "push", "origin", "main"); err == nil {
		t.Fatalf("collaborator push over the owner's quota succeeded:\n%s", out)
	}
	if got := l.ref(t, "main"); got != mainBefore {
		t.Fatalf("main moved to %s after a refused push", got)
	}
}

// A fork that would take the forking user over their quota, or of a source
// larger than MaxRepoSize, is refused with 413 and leaves no repo row or
// directory behind.
func TestForkOverRepoLimitsIsRefused(t *testing.T) {
	cases := []struct {
		name    string
		maxSize int64
		quota   int64
		fill    bool // fill alice's quota with another repo
		wantMsg string
	}{
		{name: "quota", quota: testRepoQuota, fill: true, wantMsg: "repository quota exceeded"},
		{name: "max size", maxSize: 1, wantMsg: "repository too large to fork"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := newLimitsEnv(t, tc.maxSize, tc.quota)
			ctx := context.Background()
			createUserViaAdmin(t, l.boss, "alice", "alice@example.com", "AlicePass123!", "user")
			alice := l.env.newClient()
			alice.login("alice", "AlicePass123!")
			if tc.fill {
				aliceRepo := createRepoForPush(t, l.env, alice, "mine", false)
				if err := l.env.store.SetRepoDiskSize(ctx, aliceRepo, testRepoQuota); err != nil {
					t.Fatalf("SetRepoDiskSize: %v", err)
				}
			}
			rowsBefore := countRows(t, l.env, `SELECT COUNT(*) FROM repositories`)
			dirsBefore, _ := filepath.Glob(filepath.Join(l.env.cfg.ReposDir(), "*"))

			resp, data := alice.do(http.MethodPost, "/api/v1/repos/boss/app/fork", map[string]string{}, nil)
			if resp.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(string(data), tc.wantMsg) {
				t.Fatalf("fork = %d %s; want 413 with %q", resp.StatusCode, data, tc.wantMsg)
			}
			if n := countRows(t, l.env, `SELECT COUNT(*) FROM repositories`); n != rowsBefore {
				t.Fatalf("repositories rows = %d after refused fork, want %d", n, rowsBefore)
			}
			if dirs, _ := filepath.Glob(filepath.Join(l.env.cfg.ReposDir(), "*")); len(dirs) != len(dirsBefore) {
				t.Fatalf("repos dir entries = %v after refused fork, want %v", dirs, dirsBefore)
			}
		})
	}
}

// A fork within the limits works and records the new repo's size.
func TestForkWithinLimitsRecordsSize(t *testing.T) {
	l := newLimitsEnv(t, testMaxRepoSize, testRepoQuota)
	resp, data := l.boss.do(http.MethodPost, "/api/v1/repos/boss/app/fork", map[string]string{"name": "app-copy"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("fork: %d %s", resp.StatusCode, data)
	}
	id := int64(decodeMap(t, data)["repo"].(map[string]any)["id"].(float64))
	if size, err := l.env.store.RepoDiskSize(context.Background(), id); err != nil || size <= 0 {
		t.Fatalf("fork disk_size = %d, %v; want > 0", size, err)
	}
}

// Both transports get the same PushLimit from the shared helper. Readers
// get none, and the stored size is used when the repo cannot be measured.
func TestResolveRepoAccessPushLimit(t *testing.T) {
	l := newLimitsEnv(t, testMaxRepoSize, testRepoQuota)
	ctx := context.Background()
	bossID := l.bossID
	readerID := createUserViaAdmin(t, l.boss, "reader", "reader@example.com", "ReaderPass123!", "user")
	resp, data := l.boss.do(http.MethodPost, "/api/v1/repos/boss/app/collaborators",
		map[string]string{"username": "reader", "permission": "read"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add collaborator: %d %s", resp.StatusCode, data)
	}
	httpBackend := l.env.apiSrv.Transport().HTTPBackend()
	sshBackend := l.env.apiSrv.Transport().SSHBackend()

	limits := func(userID int64) (int64, int64) {
		t.Helper()
		ha, err := httpBackend.ResolveRepoAccess(ctx, "boss", "app", &githttp.AuthUser{UserID: userID})
		if err != nil {
			t.Fatalf("HTTP ResolveRepoAccess: %v", err)
		}
		sa, err := sshBackend.ResolveRepoAccess(ctx, "boss", "app", userID)
		if err != nil {
			t.Fatalf("SSH ResolveRepoAccess: %v", err)
		}
		return ha.PushLimit, sa.PushLimit
	}

	cur, err := l.env.engine.RepoSize(ctx, l.appID)
	if err != nil {
		t.Fatalf("RepoSize: %v", err)
	}
	if h, s := limits(bossID); h != testMaxRepoSize-cur || s != h {
		t.Fatalf("PushLimit = %d (HTTP), %d (SSH); want %d", h, s, testMaxRepoSize-cur)
	}
	if h, s := limits(readerID); h != 0 || s != 0 {
		t.Fatalf("reader PushLimit = %d, %d; want 0", h, s)
	}

	// The quota is tighter than the size limit.
	others := int64(testRepoQuota - testMaxRepoSize/2)
	if err := l.env.store.SetRepoDiskSize(ctx, l.otherID, others); err != nil {
		t.Fatalf("SetRepoDiskSize: %v", err)
	}
	if h, s := limits(bossID); h != testRepoQuota-others-cur || s != h {
		t.Fatalf("PushLimit = %d, %d; want %d", h, s, testRepoQuota-others-cur)
	}
	// Over the quota, the limit is 1 byte, never 0 (no limit).
	if err := l.env.store.SetRepoDiskSize(ctx, l.otherID, 10*testRepoQuota); err != nil {
		t.Fatalf("SetRepoDiskSize: %v", err)
	}
	if h, s := limits(bossID); h != 1 || s != 1 {
		t.Fatalf("PushLimit over quota = %d, %d; want 1", h, s)
	}

	// When the repo cannot be measured, the recorded size is used.
	if err := l.env.store.SetRepoDiskSize(ctx, l.otherID, 0); err != nil {
		t.Fatalf("SetRepoDiskSize: %v", err)
	}
	if err := l.env.store.SetRepoDiskSize(ctx, l.appID, testMaxRepoSize-100); err != nil {
		t.Fatalf("SetRepoDiskSize: %v", err)
	}
	moved := l.env.engine.RepoPath(l.appID) + ".moved"
	if err := os.Rename(l.env.engine.RepoPath(l.appID), moved); err != nil {
		t.Fatalf("rename: %v", err)
	}
	t.Cleanup(func() { _ = os.Rename(moved, l.env.engine.RepoPath(l.appID)) })
	if h, s := limits(bossID); h != 100 || s != 100 {
		t.Fatalf("PushLimit from recorded size = %d, %d; want 100", h, s)
	}
}

// With no size limits configured, pushes get no PushLimit.
func TestResolveRepoAccessNoLimits(t *testing.T) {
	l := newLimitsEnv(t, 0, 0)
	ha, err := l.env.apiSrv.Transport().HTTPBackend().ResolveRepoAccess(context.Background(), "boss", "app", &githttp.AuthUser{UserID: l.bossID})
	if err != nil || ha.PushLimit != 0 {
		t.Fatalf("PushLimit with limits off = %+v, %v; want 0", ha, err)
	}
}
