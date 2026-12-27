# Vector batch size benchmark: measure and choose `vectorBatchSize`

---

## 1. Product specification

### Feature overview

`vectorBatchSize` in `cmd/grokdocs/embed_onnx.go` controls the collector flush cadence for `grokdocs embed`: after
this many vectors arrive, `flushBatch` calls `vdb.RemoveIDs`, `vdb.AddVectors`, `vdb.Save`, and
`db.MarkVectorized`. `vdb.Save` rewrites the whole per-collection FAISS `IDMap,Flat` index file every time, so the
value affects how much full-index I/O an embed run performs, while a larger value holds more vectors in memory and
loses more progress on interruption.

This is a measurement task, not a guess. Build a repeatable benchmark, run it on controlled environments/corpora,
record the numbers, and only then change the production constant and stale README text. This value is the FAISS
flush batch size; the ONNX inference batch size and token budget are a different topic, covered by
[prd-embedding-performance.md](prd-embedding-performance.md).

### Current codebase baseline

- **Constant and usage** ([embed_onnx.go](../cmd/grokdocs/embed_onnx.go)): `const vectorBatchSize = 100` (line 20).
  The collector appends each `(chunkID, vector)` result and flushes when `len(batchIDs) >= vectorBatchSize` (line 137)
  or once for the remaining partial batch at the end (line 151).
- **Flush work** ([embed_onnx.go](../cmd/grokdocs/embed_onnx.go)): `flushBatch` removes existing IDs, adds vectors,
  writes the entire FAISS index with `vdb.Save()`, and marks chunk IDs vectorized in SQLite. It logs
  `flushBatch: done` with `batch_size`, `remove_ms`, `add_ms`, `save_ms`, and `total_ms` when `-v` is set.
- **Index persistence** ([vector_onnx.go](../internal/project/vector_onnx.go)): `VectorDatabase.Save()` calls
  `faiss.WriteIndex` on the whole index. The index grows with the number of vectors in the collection.
- **Embed pipeline** ([embed.go](../cmd/grokdocs/embed.go)): `runEmbed` loads pending chunks, calls
  `embedCollectionFn`, then optionally prunes orphan vectors unless `--no-prune` is set.
- **Docs mismatch**: [README.md](../README.md) says "batch flushing of 1000 vectors", while the constant is 100.
  Update the README text as part of the measurement result.
- **Existing benchmarks**: [benchmarks/README.md](../benchmarks/README.md) documents `go test -bench` conventions;
  there is no vector batch size benchmark yet.

### User stories and requirements

- **us-01**: Add a reproducible flush benchmark that measures the full `flushBatch` loop for a matrix of corpus sizes
  and batch sizes without loading the ONNX model.
- **us-02**: Add a deterministic corpus generator and an end-to-end `embed --rebuild` procedure for confirming the
  shortlisted batch sizes through the real CLI.
- **us-03**: Record the machine/corpus metadata, raw results, decision rule, and chosen value in a committed results
  document; update `vectorBatchSize` and README only if the measured data supports it.

### Trade-offs and non-goals

- **Separate cost sources.** The isolated benchmark measures FAISS remove/add/save plus SQLite `MarkVectorized`; it does
  not include ONNX inference. The end-to-end phase includes ONNX but is slower, so use it only to confirm shortlisted
  values.
- **No production tuning knob.** Do not add a permanent CLI flag or env var just for this task; vary the constant in a
  scratch clone/worktree and rebuild for end-to-end runs. The isolated Go benchmark passes batch size as a parameter.
- **No index-type change.** `IDMap,Flat` stays. Do not change save format or move to incremental persistence here.
- **No claim without runs.** A change to the default requires at least 3 timed runs per candidate on the recorded
  environment. If nothing beats the current 100 beyond noise, keep 100 and record that result.

---

## 2. Active dashboard

- [ ] **us-01**: Isolated `BenchmarkFlushBatchSize` harness
- [ ] **us-02**: Deterministic corpus generator and end-to-end procedure
- [ ] **us-03**: Results report and decision on `vectorBatchSize`

---

## 3. Active task details

### us-01: Isolated `BenchmarkFlushBatchSize` harness

- **Objective**: Measure the cost of flushing `N` vectors in batches of `B` through the same `flushBatch` function
  used by `embed`, without ONNX inference, so the flush cadence can be compared quickly and repeatably.

- **Technical specification**:
  - Add `cmd/grokdocs/vector_batch_size_bench_test.go` with `//go:build onnx` in package `main`. It must call the real
    `flushBatch` from [embed_onnx.go](../cmd/grokdocs/embed_onnx.go), not a copied implementation.
  - Use embedding dimension `384` (the dimension of `all-MiniLM-L6-v2`; define a benchmark constant and note that it
    must match `embed.Dim()` if the model changes). Do not initialize ONNX Runtime or download the model in this
    benchmark.
  - Corpus-size candidates: `N ∈ {5000, 20000}`. Batch-size candidates per `N`: all of `{50, 100, 200, 400, 800,
    1600, 3200, 6400, N}` that are `<= N`, de-duplicated and sorted. `B = N` is the single-final-flush case.
  - For each `(N, B)` sub-benchmark (`b.Run(fmt.Sprintf("N=%d/B=%d", N, B), ...)`):
    1. Generate `N` deterministic `float32` vectors once outside the timer using a fixed seed (e.g. `math/rand`
       `rand.New(rand.NewSource(20261227))` with values in `[-1, 1]`), plus IDs `1..N`. Do not use `embed.Embed`.
    2. Use `b.StopTimer()` for per-iteration setup: create `b.TempDir()`, open a project (`project.NewProject`,
       `Init`, `OpenFTS`), open a fresh collection vector index (`OpenCollectionVector("bench", 384)`), and create the
       SQLite schema. `chunk_vectors` does not require existing `chunks` rows, so arbitrary IDs are valid.
    3. Start the timer and loop over the `N` IDs/vectors in chunks of `B`, calling
       `flushBatch(vdb, db, "bench", batchIDs, batchVecs)` exactly as the collector does. Stop the timer before closing
       the project/index.
    4. Report `saves` (number of `flushBatch` calls, `ceil(N/B)`) and `ns_per_vector` (`elapsed_ns / N`) with
       `b.ReportMetric`, or include them in the sub-benchmark name. The number of saves and `ns/op` must be visible in
       `go test -bench` output.
  - Add `benchmarks/vector_batch_size/README.md` with this command:

    ```bash
    go test -tags "fts5 onnx" -run '^$' -bench '^BenchmarkFlushBatchSize$' -benchtime=1x -count=3 -benchmem ./cmd/grokdocs
    ```

    State that `-benchtime=1x -count=3` runs each `(N, B)` case three times with one measured iteration per run; each
    case must start from an empty temporary index/database.

- **Checklist**:
  - [ ] Add `cmd/grokdocs/vector_batch_size_bench_test.go` with the deterministic matrix and real `flushBatch` calls
  - [ ] Confirm the benchmark does not initialize ONNX or read `~/.cache/grokdocs/models`
  - [ ] Add the run command and expected columns to `benchmarks/vector_batch_size/README.md`
  - [ ] Run with `-tags "fts5 onnx"` and verify every case reports `N`, `B`, saves, and `ns/op`

### us-02: Deterministic corpus generator and end-to-end procedure

- **Objective**: Provide a fixed, offline corpus and exact steps to reproduce the full `grokdocs embed --rebuild`
  timing on any machine.

- **Corpus generator** (`benchmarks/vector_batch_size/generate_corpus.py`): write this exact script and run
  `python3 benchmarks/vector_batch_size/generate_corpus.py /tmp/grokdocs-vector-batch-corpus`:

  ```python
  import os
  import random
  import sys

  root = sys.argv[1]
  files = 200
  sections = 6
  seed = 20261227
  vocab = [f"term{i:03d}" for i in range(512)]
  rng = random.Random(seed)

  for f in range(files):
      path = os.path.join(root, "docs", f"corpus-{f:04d}.md")
      os.makedirs(os.path.dirname(path), exist_ok=True)
      lines = [f"# Corpus {f:04d}"]
      for s in range(sections):
          lines.append(f"## Section {s}")
          words = [rng.choice(vocab) for _ in range(64)]
          for i in range(0, len(words), 22):
              lines.append(" ".join(words[i:i + 22]))
          lines.append("")
      with open(path, "w", encoding="utf-8") as fh:
          fh.write("\n".join(lines))
  ```

  Expected shape: 200 files, 6 sections per file, 1,200 chunks after markdown parsing (section headings split chunks
  because previous chunks exceed `DefaultChunkMinSizeChar`; each section stays below `DefaultChunkMaxSizeChar`).
  Confirm with `SELECT COUNT(*) FROM chunks` after sync; if the count differs, record it and use the actual count as
  `N_chunks`.

- **End-to-end procedure**:
  1. **Record environment** before any runs: git commit
     (`git rev-parse HEAD`), date/time, `go version`, OS and architecture, CPU model, RAM, disk type, Go module
     versions for `onnxruntime_go` and `go-faiss`, and SHA-256 of
     `~/.cache/grokdocs/models/all-MiniLM-L6-v2/{model.onnx,tokenizer.json}`. Use AC power, stop other heavy processes,
     and do not run other embedding jobs during measurement.
  2. **Baseline checks**: in a scratch checkout at the recorded commit, run
     `go test -tags fts5 ./...`, `go test -tags "fts5 onnx" ./...`, and `make build-all`.
  3. **Generate and sync the corpus**:
     `python3 benchmarks/vector_batch_size/generate_corpus.py /tmp/grokdocs-vector-batch-corpus`,
     then build the unmodified binary (`go build -tags "fts5 onnx" -o /tmp/grokdocs-batch-100 ./cmd/grokdocs`),
     `grokdocs-batch-100 -p /tmp/grokdocs-vector-batch-corpus init`, and
     `grokdocs-batch-100 -p /tmp/grokdocs-vector-batch-corpus sync`. Record the chunk count from
     `/tmp/grokdocs-vector-batch-corpus/.grokdocs/grokdocs.db` (expect 1,200). Copy this synced project once as
     `/tmp/grokdocs-vector-batch-pristine` so every timed run starts from the same database and source files.
  4. **Shortlist from us-01**: take the best `B` from each `N` in the isolated benchmark, the current `100`, and the
     neighboring values in the candidate list (for example one smaller and one larger). Normally 3 to 5 values.
  5. **Build each candidate** in a scratch clone, never in the user's main checkout:
     clone the repo at the recorded commit, replace `const vectorBatchSize = <old>` with
     `const vectorBatchSize = <B>` in `cmd/grokdocs/embed_onnx.go`, and build with
     `go build -tags "fts5 onnx" -o /tmp/grokdocs-batch-<B> ./cmd/grokdocs`.
  6. **Warm-up** once per candidate on a throwaway copy:
     `cp -R /tmp/grokdocs-vector-batch-pristine /tmp/grokdocs-batch-run` then
     `/tmp/grokdocs-batch-<B> -p /tmp/grokdocs-batch-run embed --rebuild --concurrency 1 --no-prune`.
     Delete the copy after the run. This warms the model and page cache and must not be counted.
  7. **Three timed runs per candidate**: for `run` in `1 2 3`, copy the pristine project to a fresh path, then time
     `/tmp/grokdocs-batch-<B> -p <copy> embed --rebuild --concurrency 1 --no-prune`. Measure wall time with a Python
     timer around `subprocess.run` (preferred for exactness) or `TIMEFORMAT='%3R'; time ...` in bash. Record exit code,
     wall seconds, and stderr; rerun any run where exit code is non-zero. After each timed run verify
     `SELECT COUNT(*) FROM chunk_vectors WHERE collection = 'default'` equals the chunk count and the FAISS index file
     exists.
  8. **Optional flush breakdown**: run one extra `-v` run per shortlisted `B` and sum the `save_ms` values from
     `flushBatch: done` lines in stderr. Report the sum and its percentage of wall time. Do not use this extra run as
     one of the 3 timed samples.
  9. **Decision rule**: for each candidate compute median, min, and max wall time across the 3 timed runs. Discard
     candidates whose `(max-min)/median` is greater than 0.10 and rerun them; do not pick a winner from noisy data.
     Choose the smallest `B` whose median is within 2% of the fastest median; if no candidate is faster than the
     current `100` by more than 2% of the current median, keep `100`. Prefer the smaller value on ties because it
     flushes progress more often on interruption. If the isolated benchmark shows `N=20000` differs materially from
     `N=5000`, choose for the larger-collection case and say so in the report.
  10. **Ship the result**: commit the two benchmark scripts/README and a results report (same PR or a follow-up PR as
      decided by the reviewer) containing the metadata from step 1, the full isolated table from us-01, the
      end-to-end table from step 7, and the decision. If the chosen value differs from `100`, update
      `vectorBatchSize` in `cmd/grokdocs/embed_onnx.go` and replace the README's "batch flushing of 1000 vectors"
      wording with the chosen value (and mention that it is the FAISS flush batch size).

- **Checklist**:
  - [ ] Add `benchmarks/vector_batch_size/generate_corpus.py` exactly as above
  - [ ] Add `benchmarks/vector_batch_size/README.md` with environment, setup, and run steps
  - [ ] Run the isolated benchmark and end-to-end procedure without editing the main checkout
  - [ ] Record all results and the chosen value in `benchmarks/vector_batch_size/RESULTS.md`
  - [ ] Update `vectorBatchSize` and README only if the decision rule changes the value

### us-03: Results report and decision on `vectorBatchSize`

- **Objective**: Leave a durable, reproducible record of the measurement and the chosen default.

- **Reporting template** (`benchmarks/vector_batch_size/RESULTS.md`):
  - Environment block: commit, date, machine, OS/arch, CPU, RAM, disk, Go version, `onnxruntime_go` and `go-faiss`
    versions, model/tokenizer SHA-256.
  - Isolated table: `N`, `B`, saves (`ceil(N/B)`), median/min/max total `ms`, `ns_per_vector`, and relative delta vs
    `B = 100`.
  - End-to-end table: `B`, run 1/2/3 wall seconds, median, min, max, `save_ms` sum and share when available.
  - Corpus block: generator path, seed, files, sections, actual chunk count, FAISS index size.
  - Decision block: chosen `B`, rule outcome, and whether `vectorBatchSize`/README changed.

- **Checklist**:
  - [ ] Write `benchmarks/vector_batch_size/RESULTS.md` from an actual run
  - [ ] Include raw command lines and any deviations from the procedure
  - [ ] Update `const vectorBatchSize` and `README.md` if the decision changes the value

---

## 4. Future roadmap and backlog

- [ ] **task-xx**: Re-run this procedure automatically on a release candidate if the embedding model or FAISS version
      changes
- [ ] **task-xx**: Evaluate incremental/append-only FAISS persistence only if profiling shows `vdb.Save()` remains
      dominant after the chosen batch size

---

## 5. Archive

*Completed tasks will be moved here from Sections 2 and 3.*
