# grokdocs: agent working context

Local-first search over docs, source and plain text. Go, SQLite FTS5 for keyword search, FAISS plus a local ONNX model for vectors. `README.md` describes the commands and config; `docs/architecture.md` describes the packages.

Implementing a change means working in a worktree, not in this checkout. See [Agent workflow](#agent-workflow) before the first edit.

## Agent workflow

**Rule: implementing a change happens in a fresh worktree. Do not edit files in the main checkout.** Two reasons. Branch churn stays out of the checkout the user is working in, and an uncommitted change in that checkout is no longer something you have to work around.

The worktree decides where the edits land. The credential decides which GitHub actor does the pushing, and those are separate choices.

The three helpers are `worktree`, `implementer` and `reviewer`, installed in `~/.local/bin` and therefore on PATH. Use them by name. They are not in this repo: one install serves every project, so a fix to a helper lands once and a task branch never carries a copy.

When asked to implement a feature or a fix:

1. Pick a kebab-case slug that says what the change is, not what number the issue has: `fts-rank-tiebreak`, not `issue-42`
2. Create the worktree and move into it. This prints the path and nothing else, so capture it

   ```sh
   wt=$(worktree new fts-rank-tiebreak)   # branch impl/fts-rank-tiebreak from origin/main
   cd "$wt"
   go build -tags fts5 ./...              # the module cache is shared, so no sync step
   ```

3. Implement there, in that directory, for the whole task. If the task grows a second independent change, make a second worktree rather than mixing it into the same branch
4. Check the change before committing. The `fts5` tag is required, and `onnx` adds the semantic tests:

   ```sh
   go test -tags fts5 ./...
   go test -tags "fts5 onnx" ./...
   make build-all
   ```

5. Commit and push as the implementer identity. Never plain `git commit` with the ambient git config. The messages are conventional commits, and a lefthook `commit-msg` hook runs commitlint on them, so `fix: ...` and `feat(parser): ...` pass while a bare sentence fails

   ```sh
   implementer commit "fix: break FTS score ties on path"
   implementer git push -u origin HEAD
   implementer gh pr create --fill
   ```

6. Review is the other role and the other credential, run from the main checkout:

   ```sh
   reviewer pr review <n> --approve -b "..."
   ```

   The ruleset requires one approving review on `main`. The review actor is the GitHub App, not your account, which is why it can approve a PR you authored. Its `Contents` permission is `read`, and GitHub counts an approval toward a required review only from an actor with write access, so the bot's approval is recorded and displayed as approved while the merge box still says review required. Leave the permission at `read`: a compromised key for a read-only App cannot push code. That means the owner merges with the admin bypass the ruleset grants, and the bot's approval is a second look rather than the thing that unblocks the merge. Approve only once every comment and change request is addressed. A nit does not need a change request: put it in the approval body (a typo, a name, a test message) and approve in the same pass. Use `--request-changes` when the PR must change before it merges, and approve on the re-review after the fix
7. Report back the worktree path, the branch, and the PR URL. Those three are what the user needs to look at the work
8. After the PR merges, remove the worktree from the main checkout: `worktree rm fts-rank-tiebreak`

Do not use a worktree for reading. Answering a question, grepping the code, or reviewing a PR needs no checkout and no branch, and creates clutter to clean up.

The rules that permissions do not enforce, so they are discipline:

- Never commit as the implementer in the main checkout, and never push `main` from a worktree. The ruleset's admin bypass applies to your PAT, so it will not stop you
- Never let the reviewer role commit. Its repository access is read-only and stays that way, so the review can never become pushed code
- Never approve a PR before its review comments are addressed. An approval past an open change request is the one way this gate stops meaning anything, since the owner can bypass the gate anyway
- Both wrappers read secrets from `$HOME`, so they behave the same in every worktree. Do not copy a key or a PAT into a repo, and do not add them to a worktree
- Do not patch a helper from inside this repo. `worktree`, `implementer` and `reviewer` are installed in `~/.local/bin` and maintained outside this repo, so a helper change in a task branch makes the PR unreviewable

Mechanics worth knowing:

- Worktrees live at `<parent>/.worktrees/<repo>/<slug>`, outside the repo, so no ignore entry is needed
- One worktree per task, one branch per worktree, removed after merge. `worktree prune` clears stale records left by a manual `rm -rf`
- `worktree list` shows what is checked out where, which is the first thing to run when a branch in `git branch` is checked out but not visible in the main checkout
- The helpers are installed into `~/.local/bin` rather than committed here, so a worktree uses whatever version the machine has
- The commit author name is free text. github.com renders the account that owns the author email instead, so `minhhh-agent-implementer <4078393+minhhh@users.noreply.github.com>` reads `minhhh` on the web and the agent name in `git log --format='%an'`

## Build tags

The tag changes which files exist, so a `go vet` or `go test` without tags compiles the stub paths and reports success on code it never loaded.

- `fts5` always, because the SQLite driver needs it
- `onnx` adds embedding and vector search, and links against the FAISS and ONNX Runtime C libraries
- Untagged builds compile `internal/project/vector_stub.go`, which returns the "semantic search unavailable" error path

## Guardrails

- `sync` reads source files and writes to the index. The only `os.Remove` in non-test code drops the embed pid file (`cmd/grokdocs/embed.go`); the ingest tests remove their own fixtures. Nothing in the indexing path deletes a user file
- A file that no parser claims is skipped with a warning, but an error out of `ingestFile` aborts the whole sync (`internal/ingest/ingest.go`). A change to that loop decides whether one bad file stops the run
- Files behind `//go:build onnx` do not compile in the default test run. Run both tag sets before claiming a change is tested
