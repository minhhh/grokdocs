# Sync stat gate: skip unchanged files without reading them

---

## 1. Product specification

### Feature overview

`grokdocs sync` is a one-shot offline command. For every discovered file it currently computes SHA-256 (a full
streaming read) and then reads the full file content again with `os.ReadFile` before it loads the stored file record
and checks `modified_at` or `content_hash`. An unchanged tree therefore reads every file twice on every sync.

This PRD adds a cheap stat gate in front of the content hash. Store the filesystem metadata tuple (`size`,
`mtime_ns`, `ctime_ns`, `inode`, `device`) alongside the existing `content_hash`. On sync, `stat` the file first and
skip reading it entirely when the tuple matches the stored row. When the tuple differs, fall back to the existing
SHA-256 check: a hash match updates the stored metadata without re-chunking, and a hash mismatch follows the normal
modified-file path. Add a `sync --verify` flag that bypasses the stat gate and hashes every file, for trees touched
by tools that rewrite metadata.

The change stays inside `internal/ingest`, `internal/project`, and `cmd/grokdocs/sync.go`. Search, parsing, chunking,
FAISS, and embedding are unchanged.

### Current codebase baseline

- **Sync pipeline** ([ingest.go](../internal/ingest/ingest.go)): `SyncCollection` walks each collection, workers call
  `ingestFile`, then the prune step compares the database's `files` rows with the seen set and uses content hashes to
  count moved files.
- **Per-file work** ([ingest.go](../internal/ingest/ingest.go)): `ingestFile` calls `os.Stat`, then
  `computeSHA256(absPath)`, then `os.ReadFile(absPath)`, and only after both reads calls `db.GetFile(relPath)`. The
  existing skip checks are `fileRecord.ModifiedAt == mtime` (seconds resolution) and `fileRecord.ContentHash == hash`.
  Unchanged files pay two full reads before either check runs.
- **Schema** ([fts.go](../internal/project/fts.go)): `createAllTablesSQL` defines `files(id, file_path, filename,
  size, modified_at, content_hash)`. `FileRecord`, `GetFile`, and `SaveFile` carry the same fields. `InitSchema()`
  runs `PRAGMA foreign_keys = ON` and the `CREATE TABLE IF NOT EXISTS` statements; there is no migration framework.
- **CLI** ([sync.go](../cmd/grokdocs/sync.go)): `grokdocs sync` has `--all`, `--collection`, `--no-prune`, and
  `--concurrency`, then calls `ingest.SyncCollection(proj, coll, progress, !syncNoPrune, syncConcurrency)`.
- **Release targets** ([release.yml](../.github/workflows/release.yml)): Linux amd64/arm64 and macOS arm64. Stat
  metadata fields come from `syscall.Stat_t`, whose field names differ between Darwin and Linux.

### User stories and requirements

- **us-01**: Extend the `files` schema, `FileRecord`, and `GetFile`/`SaveFile` with `mtime_ns`, `ctime_ns`, `inode`, and
  `device`, including an idempotent migration for existing databases.
- **us-02**: Use the stat tuple as a read-free fast path in `ingestFile`, keeping SHA-256 as the fallback and the
  authoritative change check.
- **us-03**: Add `sync --verify` to bypass the stat gate and hash every file, and update user/architecture docs.
- **us-04**: Cover the migration, metadata-only changes, legacy rows, stale-tuple detection, and `--verify` with tests
  under both build-tag sets.

### Trade-offs and non-goals

- **No file watcher.** FSEvents/inotify need a process that stays running. `grokdocs sync` is one-shot, so the stat
  gate plus an explicit `--verify` is the whole design.
- **Metadata is a heuristic, not proof.** A tuple match can miss an edit made by a tool that resets timestamps inside
  the filesystem's timestamp granularity. `ctime_ns` changes on writes and cannot be set by `utimes`/`touch -r`, which
  covers most metadata-preserving tools, but not every filesystem or privileged tool. `--verify` is the escape hatch.
- **Upgrade cost.** Existing rows have no stat metadata. Treat missing metadata as a tuple mismatch so the first sync
  after upgrade hashes each file once, populates the new columns, and leaves chunks/vectors intact when the hash still
  matches.
- **Unsupported platforms.** Non-Darwin/Linux builds compile a fallback that reports unavailable stat metadata and
  always takes the hash path.
- **Keep `modified_at`.** The existing seconds-resolution column stays and is updated from `info.ModTime().Unix()` for
  compatibility with existing tests and queries; the new `mtime_ns` is used by the gate.
- **No streaming or batch changes.** `computeSHA256` remains the full-file SHA-256; this PRD only avoids calling it for
  unchanged files.

---

## 2. Active dashboard

- [ ] **us-01**: `files` stat metadata schema and migration
- [ ] **us-02**: Stat-gated `ingestFile` flow with hash fallback
- [ ] **us-03**: `sync --verify` flag and docs
- [ ] **us-04**: Tests and build verification

---

## 3. Active task details

### us-01: `files` stat metadata schema and migration

- **Objective**: Persist the metadata tuple needed to compare a file without reading it, and upgrade existing
  `grokdocs.db` files without losing rows.

- **Technical specification**:
  - Add `mtime_ns INTEGER NOT NULL DEFAULT 0`, `ctime_ns INTEGER NOT NULL DEFAULT 0`,
    `inode INTEGER NOT NULL DEFAULT 0`, and `device INTEGER NOT NULL DEFAULT 0` to the `files` table definition in
    [fts.go](../internal/project/fts.go). Existing columns `size`, `modified_at`, and `content_hash` stay.
  - Extend `FileRecord` with `MtimeNs int64`, `CtimeNs int64`, `Inode int64`, `Device int64`. Update `GetFile` and
    `SaveFile` to read and write all columns. Keep `ModifiedAt` as Unix seconds.
  - Add an idempotent migration in `InitSchema()` after `createAllTablesSQL`: query `PRAGMA table_info(files)`, collect
    existing column names, and `ALTER TABLE files ADD COLUMN ...` for each missing one with its default value. A fresh
    database created from `createAllTablesSQL` already has the columns, so the migration is a no-op there.
  - Add a platform stat helper in `internal/ingest` that extracts the tuple from `os.FileInfo` without opening the
    file: `mtime_ns`, `ctime_ns`, `inode`, and `device`, plus an `ok bool` indicating whether the platform supplied
    metadata. Put `syscall.Stat_t` field access behind build-tagged files:
    - `stat_metadata_darwin.go`: `Mtimespec.Nano()`, `Ctimespec.Nano()`, `Ino`, `Dev`.
    - `stat_metadata_linux.go`: `Mtim.Nano()`, `Ctim.Nano()`, `Ino`, `Dev`.
    - `stat_metadata_other.go`: returns `ok = false` so the caller uses the hash path.
  - A row is considered to have usable stat metadata only when `Inode != 0 || Device != 0`; rows migrated with zero
    defaults are treated as missing metadata.
  - Do not change `ListCollectionFiles`; its `(id, path, hash)` shape is still what the prune/move logic needs.

- **Checklist**:
  - [ ] Extend `createAllTablesSQL` and `FileRecord` in [fts.go](../internal/project/fts.go)
  - [ ] Update `GetFile` and `SaveFile` for the four new columns
  - [ ] Add `PRAGMA table_info(files)` migration in `InitSchema()` for existing databases
  - [ ] Add the build-tagged stat metadata helper in `internal/ingest`
  - [ ] Add schema/migration tests in [fts_test.go](../internal/project/fts_test.go)
  - [ ] Update the `files` table description in [deconstructed.md](../docs/deconstructed.md) and
        [architecture.md](../docs/architecture.md)

### us-02: Stat-gated `ingestFile` flow with hash fallback

- **Objective**: Avoid reading unchanged files while preserving exact change detection, moved-file accounting, and
  existing chunk behavior.

- **Technical specification**:
  - Change `ingestFile` in [ingest.go](../internal/ingest/ingest.go) so the order is:
    1. `os.Stat(absPath)` and extract the stat tuple.
    2. `db.GetFile(relPath)`. If found, not `verify`, platform metadata is available, the stored row has usable
       metadata, and `size`, `mtime_ns`, `ctime_ns`, `inode`, and `device` all equal the current tuple, return
       `(FileUnchanged, fileRecord.ContentHash, nil, nil)` immediately. Do not open the file. Log at debug level that
       the stat gate skipped it.
    3. Otherwise compute SHA-256 with `computeSHA256(absPath)`. If the record exists and its `content_hash` equals the
       hash, update `size`, `modified_at`, `mtime_ns`, `ctime_ns`, `inode`, and `device` with `db.SaveFile` and return
       `(FileUnchanged, hash, nil, nil)` without calling `os.ReadFile` or the parser.
    4. For an added file or a hash mismatch, read the full content with `os.ReadFile` and run the existing
       create/update record, delete old chunks, parse, and `SaveChunksBatch` path. Persist the current stat tuple with
       the new hash.
  - `SyncCollection` must return the stored hash for stat-gated unchanged files so the existing prune/move code still
    sees the same `FileState` counts and `SyncResult`.
  - Thread the `--verify` boolean from `SyncCollection` into each `ingestFile` call. Use a small `SyncOptions` struct
    (`Prune`, `Concurrency`, `Verify`) passed to `SyncCollection` and update call sites/tests, or keep a wrapper with
    the old signature if that produces a smaller diff; the option must reach `ingestFile`.
  - Keep the worker error behavior: a stat or hash error still returns an error from `ingestFile` and aborts sync.
  - Guard against a file changing between `stat` and a later read: the stat gate is only an optimization; `--verify`
    and the next sync reconcile any race.

- **Checklist**:
  - [ ] Reorder `ingestFile` to stat, load file record, stat-gate, hash, read content only on change
  - [ ] Persist the full metadata tuple on add, hash-match metadata update, and modification
  - [ ] Pass `Verify` through `SyncCollection` into `ingestFile`
  - [ ] Keep moved-file detection unchanged by returning the stored hash on the fast path
  - [ ] Add debug logs distinguishing stat-match skips from hash-match skips
  - [ ] Update `sync` flow description in [architecture.md](../docs/architecture.md) and
        [deconstructed.md](../docs/deconstructed.md)

### us-03: `sync --verify` flag and user docs

- **Objective**: Give users an explicit way to force full hashing when they know metadata may be stale.

- **Technical specification**:
  - Add a `--verify` boolean flag (default false) to `sync` in [sync.go](../cmd/grokdocs/sync.go): ignore stored stat
    metadata and hash every discovered file on this run. It does not imply re-parsing: files whose hash matches the
    stored hash remain `unchanged` and keep their chunks.
  - Pass the flag into `SyncCollection` via the same `SyncOptions` struct used by us-02. `--verify` does not change
    pruning; `--no-prune` keeps its existing meaning.
  - Document the flag and the stat-metadata behavior in [README.md](../README.md) (CLI flag table and incremental
    sync description): the fast path uses file metadata, and `--verify` should be used after tools that preserve
    timestamps or when files may have changed without a metadata change.

- **Checklist**:
  - [ ] Add `--verify` flag and wire it to `SyncOptions.Verify`
  - [ ] Update the README CLI flag table and incremental sync bullet
  - [ ] Confirm `--verify` only bypasses the stat gate and does not force modifications/re-chunking

### us-04: Tests and build verification

- **Objective**: Prove the migration and gate behavior under both build-tag configurations.

- **Technical specification**:
  - **Schema tests** in [fts_test.go](../internal/project/fts_test.go):
    - Fresh `InitSchema()` creates all four new columns.
    - Migration test: create a database with the old `files` schema (without the new columns), insert a row, call
      `InitSchema()`, and assert the columns exist, the old row survives, and new defaults are zero.
    - `SaveFile`/`GetFile` round-trips `mtime_ns`, `ctime_ns`, `inode`, and `device`.
    - Running `InitSchema()` twice is idempotent.
  - **Ingest tests** in [ingest_test.go](../internal/ingest/ingest_test.go) (use the stat helper to read the test
    file's tuple):
    - Unchanged file: first sync succeeds; second sync returns `Unchanged` and leaves stored metadata and chunk IDs
      unchanged.
    - Metadata-only change: `os.Chtimes` (same content, different mtime) returns `Unchanged`, updates the stored tuple,
      and does not delete/recreate chunks.
    - Hash-match after tuple mismatch: chmod or touch changes the tuple without changing content; sync hashes once,
      updates metadata, and reports `Unchanged`.
    - Stale tuple detection: write new content, then overwrite the DB row's stat columns with the file's current tuple
      while keeping the old `content_hash`; a normal sync skips the file as `Unchanged` (proving the gate), and a
      `verify=true` sync detects `Modified` and indexes the new content.
    - Legacy/missing metadata: a row with zero `inode`/`device` forces one hash; if the hash matches, metadata is
      populated and chunks stay; the next sync takes the stat path.
    - Added, deleted, and moved files keep the existing `TestSyncCollectionResult` counts.
  - **Verification commands**:
    - `go test -tags fts5 ./...`
    - `go test -tags "fts5 onnx" ./...`
    - `make build-all`

- **Checklist**:
  - [ ] Add schema/migration tests in [fts_test.go](../internal/project/fts_test.go)
  - [ ] Add stat-gate, metadata-only, legacy-row, and `--verify` tests in
        [ingest_test.go](../internal/ingest/ingest_test.go)
  - [ ] Update any `SyncCollection` call sites affected by `SyncOptions`
  - [ ] Run both test tag sets and `make build-all`

---

## 4. Future roadmap and backlog

- [ ] **task-xx**: Add sync counters for stat-gate skips vs hash checks if sync output needs more observability
- [ ] **task-xx**: Evaluate batching `GetFile` lookups for large trees if per-file SQLite queries become a measured
      bottleneck

---

## 5. Archive

*Completed tasks will be moved here from Sections 2 and 3.*
