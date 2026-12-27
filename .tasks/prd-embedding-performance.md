# Embedding performance: dynamic batching and content-hash cache

---

## 1. Product specification

Reduce wall-clock time for `grokdocs embed` and `grokdocs search` without changing retrieval quality or the search
architecture.

### Feature overview

`grokdocs` embeds chunks with `all-MiniLM-L6-v2` (384-dim output, 512-token max window, 1500-char chunk cap) using
`onnxruntime_go` and stores vectors in per-collection FAISS `IDMap,Flat` indexes. Today, `embed.Embed` pads every
chunk to a fixed `[1, 512]` tensor, allocates and destroys ONNX tensors on every call, and runs one chunk at a time
at default `--concurrency 1`. When a file is edited or moved, `sync` deletes and recreates its `chunks` rows with new
IDs, so `embed` recomputes vectors even for unchanged chunk text.

This PRD covers two independent improvements:

1. **Dynamic sequence length and batched embedding (`EmbedBatch`)**: Run ONNX inference at `[B, L]` where `L` is the
   actual max token length of the batch (capped at 512, optionally rounded up to a multiple of 8 or 16), bucket chunks
   by token length under a padded-token budget, parallelize Go tokenization, configure ONNX intra-op threads
   explicitly, and reuse tensor backing buffers where practical.
2. **Content-hash vector cache in SQLite**: Persist computed vectors in a standalone `embedding_cache` table keyed by
   `(content_hash, model_version)` so `grokdocs embed` reuses cached vectors across file moves, unchanged chunks, and
   duplicate text blocks without invoking ONNX.

### Current codebase baseline

- **Model and constants** ([downloader.go](../internal/embed/downloader.go)): `ModelName = "all-MiniLM-L6-v2"`,
  `ModelFileName = "model.onnx"`, `VocabFileName = "tokenizer.json"`, `maxSeqLen = 512`. Cached under
  `~/.cache/grokdocs/models/all-MiniLM-L6-v2/`.
- **Tokenizer** ([tokenizer.go](../internal/embed/tokenizer.go)): `Tokenizer` interface exposes
  `Encode(text string, maxLength int) (inputIDs, attentionMask, tokenTypeIDs []int64)`. Both `WordPieceTokenizer`
  (used by `all-MiniLM-L6-v2`) and `UnigramTokenizer` always allocate and zero-pad all three slices to `maxLength`.
- **ONNX session and pooling** ([embed.go](../internal/embed/embed.go), `//go:build onnx`): `GetGlobalEmbedder()`
  calls `ort.GetInputOutputInfo(mf.ModelPath)`, sets `SetIntraOpNumThreads(0)`, `SetInterOpNumThreads(0)`, and
  `ort.ExecutionModeSequential`, and opens `ort.DynamicAdvancedSession`. `Embed(text)` creates three `[1, 512]`
  tensors per call. `meanPool` currently allocates a single `[]float32` of length `hiddenDim` and indexes
  `attentionMask[s]` without a batch offset, so it only handles `batchSize == 1`.
- **Chunking** ([parser.go](../internal/parser/parser.go)): `DefaultChunkMaxSizeChar = 1500`,
  `DefaultChunkMinSizeChar = 200`, `DefaultChunkOverlap = 10`.
- **Embed CLI pipeline** ([embed.go](../cmd/grokdocs/embed.go), [embed_onnx.go](../cmd/grokdocs/embed_onnx.go)):
  `runEmbed` loads `(c.id, c.text_content)` for a collection, filters out `db.GetVectorizedChunkIDs(coll)` unless
  `--rebuild` is set, and calls `embedCollectionImpl`. Workers call `embed.Embed(text)` per chunk (skipping chunks
  with `len(strings.TrimSpace(text)) < 3`), and a collector flushes every `vectorBatchSize = 100` chunks via
  `flushBatch` (`vdb.RemoveIDs` -> `vdb.AddVectors` -> `vdb.Save` -> `db.MarkVectorized`).
- **SQLite schema** ([fts.go](../internal/project/fts.go)): No separate migration framework. `FTSDatabase.InitSchema()`
  enables `PRAGMA foreign_keys = ON` and executes `createAllTablesSQL` with `CREATE TABLE IF NOT EXISTS` statements.
  All `FTSDatabase` methods guard SQLite access with `fts.mu.Lock()`. `chunks` has no `content_hash` column;
  `files.content_hash` uses hex-encoded SHA-256 ([ingest.go](../internal/ingest/ingest.go)).
- **Search path** ([search_onnx.go](../cmd/grokdocs/search_onnx.go)): `searchSemantic` calls `embed.Embed(query)` and
  `vdb.Search(vec, limit)`. It does not read the cache; it benefits passively when `Embed` uses `[1, L]`.

### User stories and requirements

- **us-01**: Dynamic sequence length and batched embedding (`EmbedBatch`) in `internal/embed` and `cmd/grokdocs`.
- **us-02**: ONNX dynamic-axis verification, CPU profiling, and comparative benchmarks (`[1, 512]` vs `[1, L]` vs
  `[B, L]`, plus `--concurrency` interaction).
- **us-03**: SQLite content-hash vector cache (`embedding_cache`) integrated into `grokdocs embed`, with `--rebuild`
  bypass and stale `model_version` pruning.
- **us-04**: Cross-tag verification (`fts5` and `fts5 onnx`) and release build checks (`make build-all`).

### Trade-offs and non-goals

- **Boundary stability of content-hash caching**: Hashing normalized or raw `chunk.text_content` is best-effort. It
  hits on moved or renamed files, unchanged chunks within an edited file, and duplicated blocks across files. It
  misses on edited chunks and on chunks whose split boundaries shift when earlier markdown headings or `chunkx`
  splits change. Changing the chunker for content-defined boundaries is out of scope.
- **Search path unchanged**: `searchSemantic` in [search_onnx.go](../cmd/grokdocs/search_onnx.go) stays untouched and
  never queries `embedding_cache`. Query embedding gets faster automatically from `[1, L]` dynamic sequence length in
  `embed.Embed`.
- **No schema migration of `chunks`**: Computing SHA-256 of `text_content` in Go during `embed` avoids adding a
  column and backfilling existing `grokdocs.db` files. `embedding_cache` is an additive `CREATE TABLE IF NOT EXISTS`
  table in `createAllTablesSQL`.

---

## 2. Active dashboard

- [ ] **us-01**: Dynamic sequence length and batched embedding (`EmbedBatch`)
- [ ] **us-02**: ONNX dynamic-axis verification and embedding benchmarks
- [ ] **us-03**: Content-hash vector cache in SQLite (`embedding_cache`)
- [ ] **us-04**: Build-tag and regression verification

---

## 3. Active task details

### us-01: Dynamic sequence length and batched embedding (`EmbedBatch`)

- **Objective**: Replace fixed `[1, 512]` single-chunk inference with dynamic `[B, L]` batched inference while keeping
  output vectors numerically equivalent (within floating-point tolerance) and preserving input chunk order for FAISS
  chunk IDs.

- **Technical specification**:
  - **Tokenizer unpadded output** ([tokenizer.go](../internal/embed/tokenizer.go)):
    - Add an encoding method (or helper) on `Tokenizer` (implemented by both `WordPieceTokenizer` and
      `UnigramTokenizer`) that returns unpadded token IDs truncated to `maxLength` (including `[CLS]`/`[SEP]` or
      `<s>`/`</s>`), along with the tokenizer's `PadID() int64`.
    - Keep `Encode(text string, maxLength int)` working for existing callers and unit tests, or delegate it to the
      unpadded method plus padding.
  - **Dynamic sequence length** ([embed.go](../internal/embed/embed.go)):
    - For a batch of `B` tokenized sequences with lengths `len_0 .. len_{B-1}`, compute `L = max(len_i)`, clamped to
      `[1, maxSeqLen]`.
    - Optionally round `L` up to a multiple of 8 or 16 (capped at `maxSeqLen`) to improve SIMD/GEMM alignment and
      reduce distinct tensor shapes seen by ONNX Runtime's memory arena; benchmark rounded vs exact `L` in `us-02`.
    - Update `Embed(text string)` to run at `[1, L]` (or delegate to `EmbedBatch([]string{text})`) so single-query
      search in [search_onnx.go](../cmd/grokdocs/search_onnx.go) also avoids 512-token padding.
  - **Batched API and length bucketing** ([embed.go](../internal/embed/embed.go)):
    - Add `EmbedBatch(texts []string) ([][]float32, error)` (or flat `[]float32` + dim helper if preferred by
      `embed_onnx.go`; preserve 1-to-1 index correspondence with `texts`).
    - Tokenize all input `texts` in parallel across Go workers (pure Go CPU work, no CGo/ONNX lock contention).
    - Sort indices by token length ascending so chunks of similar length land in the same ONNX batch, avoiding padding
      short chunks (e.g. 40 tokens) to a 512-token neighbor.
    - Partition sorted indices into micro-batches using a padded-token budget (default target ~2048 to 4096 padded
      tokens, i.e. `B * L <= maxBatchTokens`, with a sensible max batch size cap such as 32 or 64 and at least 1 item
      per batch).
    - Scatter batch outputs back to their original input positions before returning so FAISS chunk IDs remain aligned.
  - **Masked per-row mean pooling and L2 normalization** ([embed.go](../internal/embed/embed.go)):
    - Replace the single-row `meanPool` with a batched implementation producing `B` vectors of length `hiddenDim`:
      for each row `b` in `[0, B)`, sum `data[b*seqLen*hiddenDim + s*hiddenDim + h]` over positions where
      `attentionMask[b*seqLen + s] == 1`, divide by that row's non-zero mask count, then call `l2Normalize` on row `b`.
  - **ONNX Runtime threading and buffer reuse** ([embed.go](../internal/embed/embed.go)):
    - Configure `SetIntraOpNumThreads` explicitly instead of passing `0` blindly (default `runtime.NumCPU()` for the
      single batched session, with `SetInterOpNumThreads(1)` and `ExecutionModeSequential`). `--concurrency` controls
      the number of parallel Go tokenization workers inside `EmbedBatch`; ONNX inference always runs through the one
      global session and is never called concurrently based on `--concurrency`. This keeps tokenization parallel,
      avoids thread oversubscription between worker goroutines and intra-op threads, and makes batching deterministic.
    - Reuse backing `[]int64` slices (`inputIDs`, `attentionMask`, `tokenTypeIDs`) per batch worker (e.g. via pre-sized
      buffers or `sync.Pool`) to reduce Go heap allocations and CGo copy overhead across batches.
  - **Pipeline integration** ([embed_onnx.go](../cmd/grokdocs/embed_onnx.go), [embed.go](../cmd/grokdocs/embed.go)):
    - Update `embedCollectionImpl` to group pending chunks (after filtering `len(strings.TrimSpace(text)) < 3`) into
      windows and call `embed.EmbedBatch`, feeding resulting `(chunkID, vector)` pairs to `flushBatch` and updating
      `progress` incrementally.
    - Respect `ctx.Done()` between micro-batches so `SIGINT`/`SIGTERM` stops promptly without losing already-flushed
      batches.
    - `--concurrency` sizes the parallel tokenization worker pool inside `EmbedBatch`; batch partitioning and ONNX
      inference stay serialized through the single session with explicit intra-op threads.

- **Checklist**:
  - [ ] Add unpadded encoding and `PadID()` to `Tokenizer`, `WordPieceTokenizer`, and `UnigramTokenizer` in
        [tokenizer.go](../internal/embed/tokenizer.go)
  - [ ] Add unit tests in [tokenizer_test.go](../internal/embed/tokenizer_test.go) covering unpadded lengths, truncation
        at `maxSeqLen`, and `PadID()` for both tokenizers
  - [ ] Fix `meanPool` in [embed.go](../internal/embed/embed.go) to pool per row `[B, L, H]` using per-row
        `attentionMask` and L2-normalize each row independently
  - [ ] Implement `EmbedBatch(texts []string)` with parallel Go tokenization, length sorting, token-budget batching
        (`B * L <= budget`), reusable backing buffers, and order restoration
  - [ ] Update `Embed(text string)` to use dynamic sequence length `[1, L]`
  - [ ] Configure ONNX intra-op / inter-op thread counts explicitly in `GetGlobalEmbedder()`
  - [ ] Wire `embedCollectionImpl` in [embed_onnx.go](../cmd/grokdocs/embed_onnx.go) to use `embed.EmbedBatch` with
        cancellation checks and progress updates
  - [ ] Add unit tests in [embed_test.go](../internal/embed/embed_test.go) verifying:
    - Cosine similarity >= 0.9999 between fixed `[1, 512]` and dynamic `[1, L]` embeddings on short, medium, and
      max-length inputs
    - Exact order preservation and tolerance-based vector parity (cosine similarity >= 0.9999, not bitwise identity)
      between `EmbedBatch` (mixed-length inputs) and individual `Embed` calls
    - Empty batch and single-item batch edge cases

---

### us-02: ONNX dynamic-axis verification and embedding benchmarks

- **Objective**: Confirm that the downloaded `all-MiniLM-L6-v2` `model.onnx` supports dynamic `[batch, seq_len]` axes
  and measure real throughput and CPU profiles before and after batching.

- **Technical specification**:
  - **Dynamic-axis verification**:
    - Inspect `inputInfo` and `outputInfo` returned by `ort.GetInputOutputInfo(mf.ModelPath)` in
      [embed.go](../internal/embed/embed.go) (dynamic axes report `-1` in `Dimensions`).
    - Verify inference succeeds on `[1, 16]`, `[1, 128]`, `[8, 64]`, and `[16, 256]` against the cached
      `~/.cache/grokdocs/models/all-MiniLM-L6-v2/model.onnx`.
    - **Fallback plan**: If a model has fixed batch or sequence dimensions (`dim > 0` instead of `-1`), detect it from
      `inputInfo` during `GetGlobalEmbedder()`, log a warning, and fall back to the model's declared static shape:
      pad to the static `seqLen` when fixed, and when the batch axis is fixed at `B_fixed`, only invoke the model
      with batches of exactly `B_fixed` items (split larger requests and refuse a request smaller than `B_fixed`). A
      fixed batch axis of 1 therefore forces one item per call; do not assume `batchSize == 1` for any fixed batch
      axis. Document how to re-export `all-MiniLM-L6-v2` with dynamic axes (`optimum-cli export onnx`) if needed.
  - **Profiling and benchmarking**:
    - Add Go benchmarks in [embed_test.go](../internal/embed/embed_test.go) (behind `//go:build onnx`) comparing:
      1. Baseline fixed `[1, 512]` single-chunk `Embed`
      2. Dynamic `[1, L]` single-chunk `Embed`
      3. Batched `[B, L]` `EmbedBatch` across token budgets (e.g. 2048 vs 4096) and sequence-length rounding (exact `L`
         vs multiple of 8 vs multiple of 16)
      4. `--concurrency` sweep (`1`, `2`, `4`) for the tokenization worker pool, with ONNX inference fixed to one
         session and explicit `SetIntraOpNumThreads` settings
    - Capture `cpu.pprof` on a representative corpus (mixed short and long chunks) to verify tokenization vs ONNX
      inference vs `flushBatch` (`vdb.Save()`) time breakdown.

- **Checklist**:
  - [ ] Verify `all-MiniLM-L6-v2` `model.onnx` input/output axes via `ort.GetInputOutputInfo` and test `[B, L]` shapes
  - [ ] Add static-axis detection and safe fallback in `GetGlobalEmbedder()` in [embed.go](../internal/embed/embed.go)
  - [ ] Add benchmarks in [embed_test.go](../internal/embed/embed_test.go) comparing `[1, 512]`, `[1, L]`, and `[B, L]`
        (exact vs rounded `L`, token budget 2048 vs 4096)
  - [ ] Run CPU profiling (`-cpuprofile cpu.pprof`) and record measured chunks/sec and thread-count findings before
        finalizing default batch budget and intra-op thread count

---

### us-03: Content-hash vector cache in SQLite (`embedding_cache`)

- **Objective**: Cache computed embeddings by `(content_hash, model_version)` in SQLite so `grokdocs embed` skips
  ONNX inference whenever a pending chunk's text was already embedded under the same model.

- **Technical specification**:
  - **Schema** ([fts.go](../internal/project/fts.go)):
    - Add to `createAllTablesSQL` (matches the repo's `CREATE TABLE IF NOT EXISTS` pattern in `InitSchema()`):

      ```sql
      CREATE TABLE IF NOT EXISTS embedding_cache (
          content_hash  TEXT NOT NULL,
          model_version TEXT NOT NULL,
          dim           INTEGER NOT NULL,
          vector        BLOB NOT NULL,
          PRIMARY KEY (content_hash, model_version)
      );
      ```

    - No foreign key to `chunks`, so cached vectors survive when `sync` deletes and recreates chunks on file edit or
      move.
    - `model_version` identifies the exact vector producer, not just the model name: derive it as
      `embed.ModelName` + a manual cache schema version (e.g. `v1`, bumped when pooling, normalization, or blob
      encoding changes) + a hex SHA-256 fingerprint over `model.onnx` and `tokenizer.json`. Changing weights,
      tokenizer, or vector post-processing therefore invalidates cached vectors under the same model name. Pass
      `modelVersion string` as a parameter to `FTSDatabase` methods so `internal/project` does not need to import
      `internal/embed` or require the `onnx` build tag; compute it once per `embed` run via an `embed` helper.
    - `vector` stores `dim` IEEE-754 `float32` values in little-endian byte order (`4 * dim` bytes, encoded/decoded via
      `math.Float32bits` / `binary.LittleEndian`). Validate `len(blob) == dim*4` and `dim == expectedDim` on read;
      treat malformed or mismatched rows as cache misses.
  - **Database methods** ([fts.go](../internal/project/fts.go)):
    - `GetCachedEmbeddings(hashes []string, modelVersion string, expectedDim int) (map[string][]float32, error)`:
      Deduplicate input `hashes`, query `SELECT content_hash, dim, vector FROM embedding_cache WHERE model_version = ?
      AND content_hash IN (...)` in batches of 300 to 500 (well under SQLite's variable limit), and decode matching
      BLOBs into `[]float32`.
    - `PutCachedEmbeddings(entries []CachedEmbedding, modelVersion string) error`: Insert or replace
      `(content_hash, model_version, dim, vector)` inside a single transaction per batch using
      `INSERT OR REPLACE INTO embedding_cache`.
    - `PruneStaleEmbeddingCache(currentModelVersion string) (int64, error)`: Execute
      `DELETE FROM embedding_cache WHERE model_version != ?` and return deleted row count.
    - All methods acquire `fts.mu.Lock()` consistent with the rest of `FTSDatabase`.
  - **Hashing helper**:
    - Compute hex-encoded SHA-256 of `chunk.text_content` (same `crypto/sha256` + `%x` convention used for files in
      [ingest.go](../internal/ingest/ingest.go)).
  - **Embed pipeline integration** ([embed.go](../cmd/grokdocs/embed.go) and
    [embed_onnx.go](../cmd/grokdocs/embed_onnx.go)):
    - When `rebuild == false`:
      1. Filter out trivial chunks (`len(strings.TrimSpace(text)) < 3`).
      2. Compute `content_hash` for all pending chunks and call `db.GetCachedEmbeddings(hashes, cacheVersion, dim)`,
         where `cacheVersion` is the model-name + schema-version + model/tokenizer fingerprint key.
      3. Partition pending chunks into cache hits and cache misses:
         - **Hits**: Add cached `(chunkID, vector)` pairs directly to FAISS via `flushBatch` (which calls
           `vdb.RemoveIDs`, `vdb.AddVectors`, `vdb.Save`, `db.MarkVectorized`), skipping ONNX.
         - **Misses**: Run `embed.EmbedBatch` (deduplicating identical `content_hash` values within the same run so
           duplicate chunks in one batch are embedded only once), flush to FAISS, and write newly computed vectors to
           `embedding_cache` via `db.PutCachedEmbeddings`.
    - When `rebuild == true` (`--rebuild`):
      - Bypass `embedding_cache` reads so every chunk is freshly embedded through ONNX.
      - Overwrite `embedding_cache` entries with the newly computed vectors (via `INSERT OR REPLACE`) so future
        non-rebuild runs see fresh vectors.
    - Stale model pruning:
      - Call `db.PruneStaleEmbeddingCache(cacheVersion)` during `runEmbed` (or during the prune step unless
        `--no-prune` is set) and log the count of pruned stale cache rows at debug/info level.
    - Progress and logging:
      - Report cache hits vs ONNX-computed chunks in `runEmbed` stderr output (e.g.
        `Collection "default": embedded 420 chunks (380 cached, 40 computed)`).

- **Checklist**:
  - [ ] Add `embedding_cache` table to `createAllTablesSQL` in [fts.go](../internal/project/fts.go)
  - [ ] Implement `EncodeVector` / `DecodeVector` (little-endian `float32` BLOB) helpers in
        [fts.go](../internal/project/fts.go)
  - [ ] Add cache-version derivation in `internal/embed` (`model name` + cache schema version + SHA-256 of
        `model.onnx` and `tokenizer.json`) and use it for cache reads, writes, and stale pruning
  - [ ] Implement `GetCachedEmbeddings`, `PutCachedEmbeddings`, and `PruneStaleEmbeddingCache` on `FTSDatabase` with
        batched `IN (...)` queries and `fts.mu` locking
  - [ ] Add unit tests in [fts_test.go](../internal/project/fts_test.go) (runs under `fts5` tag) covering:
    - Round-trip float32 BLOB encode/decode fidelity
    - Batched lookup exceeding single query batch size (e.g. >500 hashes)
    - Survival of `embedding_cache` rows after `DeleteFile` / `DeleteChunksForDocument`
    - `model_version` isolation, invalidation when the model/tokenizer fingerprint or schema version changes, and
      `PruneStaleEmbeddingCache`
    - Graceful handling of dim mismatch or corrupted BLOB length
  - [ ] Integrate cache lookup, hit/miss routing, in-batch hash deduplication, `--rebuild` bypass, and stale-model
        pruning into [embed_onnx.go](../cmd/grokdocs/embed_onnx.go) and [embed.go](../cmd/grokdocs/embed.go)
  - [ ] Add end-to-end tests in [embed_test.go](../cmd/grokdocs/embed_test.go) (or an `onnx`-tagged test file)
        verifying:
    - Re-embedding after file move or chunk recreation hits cache and writes vectors to FAISS under new chunk IDs
    - `--rebuild` bypasses cache and recomputes vectors
    - `searchSemantic` returns expected results for cache-populated FAISS entries

---

### us-04: Build-tag and regression verification

- **Objective**: Confirm that both build configurations compile and pass all tests without regressions.

- **Checklist**:
  - [ ] Run `go test -tags fts5 ./...` and verify all SQLite, tokenizer, parser, ingest, and CLI tests pass
  - [ ] Run `go test -tags "fts5 onnx" ./...` and verify all ONNX embedding, batching, cache, and search tests pass
  - [ ] Run `make build-all` and verify both `grokdocs-fts` and `grokdocs-full` build cleanly
  - [ ] Verify `git diff` leaves [search_onnx.go](../cmd/grokdocs/search_onnx.go) untouched (search remains cache-free)

---

## 4. Future roadmap and backlog

- [ ] **task-xx**: Reduce FAISS `vdb.Save()` frequency during large `embed` runs (currently rewrites the entire
      `grokdocs-{collection}.index` file every `vectorBatchSize = 100` chunks in
      [embed_onnx.go](../cmd/grokdocs/embed_onnx.go); checkpointing on a larger interval or time cadence plus final
      save would cut disk I/O on large collections)
- [ ] **task-xx**: Add optional `embedding_cache` size management (e.g. `last_used_at` column or CLI command to vacuum
      entries not referenced by any current chunk) if `grokdocs.db` grows large over time
- [ ] **task-xx**: Evaluate INT8-quantized `all-MiniLM-L6-v2` ONNX model for additional CPU speedup after `[B, L]`
      batching is in place

---

## 5. Archive

*Completed tasks will be moved here from Sections 2 and 3.*
