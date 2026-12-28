# Recipes

## Add an API endpoint

1. **Decide the permission.** Pick from the helpers in `api/middleware.go`: `requireUser`, `requireAdmin`, or `resolveRepo(w, r, requireWrite, requireOwner)` for repo routes. For anything that changes data on a repo, also decide whether authors (not only writers) may do it, and add that check in the handler like the issue handlers do.
2. **Write the handler** in the file for its area (for example `issues.go`) as `func (s *Server) handleXxx(w http.ResponseWriter, r *http.Request)`:
   - For repo routes call `resolveRepo` first and return if it fails.
   - Parse path values with `parsePathInt` / `parsePathInt64` and query values with `parseQueryInt`.
   - Decode JSON with `decodeJSON` (1 MiB cap). Use pointer fields for optional "patch" values. Use `decodeOptionalJSON` when the body may be empty.
   - Call the store, and on error call `writeStoreError`. For Git errors call `writeGitError`.
   - Respond with `writeJSON(w, status, types.ThingResponse{Thing: value})`. Define the response struct in `internal/api/types`, in the file for its area,, never as `map[string]any`. Reuse an existing struct when the shape is the same, and use `types.OKResponse{OK: true}` for a bare success reply.
3. **Register the route** in `registerRoutes` in `server.go`: `s.mux.HandleFunc("PATCH /api/v1/repos/{owner}/{repo}/things/{id}", s.handleUpdateThing)`. Wrap with `s.rateLimit(limiter, handler)` for abuse-prone routes, and add a limiter field in `NewServer` if you need a new one.
4. **CSRF and PAT-write enforcement are automatic** for any non-GET route, because `serveAPI` does them before routing. GET routes are open to any valid PAT, including read-only ones, so a GET that exposes private data must go through `resolveRepo` (or an equivalent visibility check).
5. **Test it** in `internal/api` with `newTestEnv`. Cover: success, anonymous, a non-collaborator on a private repo (must be 404), and a read-only PAT on mutating routes (must be 403).
6. **Document it** in [api.md](api.md).

## Add a store method

1. Put it in the file for its domain (`users.go`, `repos.go`, `issues.go`, `pulls.go`).
2. Signature: `func (s *Store) DoThing(ctx context.Context, ...) (*Thing, error)`.
3. Use `?` placeholders only. Build dynamic `SET` and `WHERE` lists from fixed fragments, like `UpdateIssue` and `buildIssueFilterWhere`.
4. Use a transaction (`s.db.BeginTx`, `defer tx.Rollback()`) for multi-statement changes. Inside it use only `tx`. Reload with `s.get...` after `Commit`.
5. Map errors: `sql.ErrNoRows` to `ErrNotFound`, unique violations to `fmt.Errorf("%w: ...", ErrConflict)`, foreign-key violations to `ErrNotFound` or `ErrInvalidInput`, bad input to `fmt.Errorf("%w: ...", ErrInvalidInput)`. Other errors get wrapped with `fmt.Errorf("doing thing: %w", err)`.
6. Timestamps: use `nowUTC()`. If a user is embedded in the result, select only public columns.
7. If you add a column or table, add a migration (below) and update the relevant `...SelectCols` constants and `scan...` functions together.
8. Add a test in `store/store_test.go` (external package, `newTestStore`).

## Add a migration

1. Create `backend/internal/db/migrations/002_<short_name>.sql` (next number, zero-padded). Do not edit `001_initial.sql` or any earlier file.
2. Write the SQL. For example:
   ```sql
   ALTER TABLE repositories ADD COLUMN archived INTEGER NOT NULL DEFAULT 0;
   CREATE INDEX idx_repositories_archived ON repositories(archived);
   ```
3. Update the store models, queries, and scan code.
4. Run `make migrate` against a scratch `DATA_DIR`, or run `go test ./internal/db ./internal/store`. The file is embedded at build time, so rebuild after adding it.
5. Remember that existing databases run only the new file, while fresh databases run all files in order. SQLite's `ALTER TABLE` is limited, so changes to constraints may need a table rebuild in SQL.

## Changing email wording

Each email has an HTML part and a plain-text part. They are written twice, so edit both.

1. **Edit the HTML** in `backend/internal/mail/templates/<email>.templ` (`invite`, `reset`, `two_factor`, `thread`). Shared page parts (logo, frame, eyebrow, heading, paragraph, button, footer) are in `layout.templ`.
2. **Edit the text** in `backend/internal/mail/templates/<email>.txt.tmpl`. It defines `heading`, `body`, `button_label`, and `footer`. The shared frame is `templates/layout.txt.tmpl`.
3. **Keep logic in Go.** `mail/templates.go` builds the data (subject, URL, short SHA, formatted duration, which events quote the body). Only wording and markup go in `mail/templates/`. That package must not import `mail`. A new field means a change in the data struct in `mail/templates/templates.go` and in `mail/templates.go`.
4. **Regenerate** with `make generate-backend`. It writes the `*_templ.go` files. Commit them. `make check-generate` fails if they are stale, and `make build-backend` and `make test-backend` regenerate them first.
5. **Test it.** `mail_test.go` checks that every event line appears in both the HTML and the text, and that user input is escaped in HTML and literal in text. Add a case there for a new event or line.
6. **Look at it.** Run `make preview-emails`. It renders every email with sample data into `backend/build/emails/`. Open `index.html` there in a browser. The samples live in `backend/cmd/mail-preview/main.go`. Add one there for a new event or line.

## Add a Git engine operation

1. Add a method on `*Engine` in the file that matches its area (`browse.go` for reads, `merge.go` for PR and merge work, `engine.go` for lifecycle).
2. Validate every ref with `ValidateRef` and every path with `cleanRelPath` before using them. Prefer resolving to a full SHA with `ResolveRef` and building specs like `sha + ":" + path`.
3. Run Git through `e.gitRepo(ctx, repoID, args...)` (or `gitRepoWithInput` for stdin and extra env). Put refs after options and use `--` before paths. Never build a shell string.
4. If the operation changes refs or repo files, take `e.repoLock(repoID)` (or `lockTwo` for two repos). Reads do not need the lock.
5. Return the existing error types: wrap `ErrInvalidRef`, `ErrInvalidPath`, or `ErrInvalidArg` with `fmt.Errorf("%w: ...")`, and return `ErrNotFound` for missing refs or objects. If you add a new error, add it to `git/types.go` and to `writeGitError` in `api/server.go`, or it will become a 500.
6. Add the JSON-tagged result type to `git/types.go` if needed.
7. Test it in `git/engine_test.go` with a real repo (use `commitFilesToRepo`). Add a hostile-input case if the method takes a ref or path.
8. Expose it from a handler (see "Add an API endpoint"). Always run the handler through `resolveRepo` first.
