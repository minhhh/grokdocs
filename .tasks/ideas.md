# Ideas and backlog

A single home for improvement ideas that are not yet a PRD and for tracking where the ones that are went. Add new
ideas under `Inbox / to categorize`, tag them with area prefixes (`[perf]`, `[sync]`, `[embed]`, `[search]`, `[dx]`,
`[docs]`), and move the bullet to the right section as it progresses. Link the PRD or PR instead of copying its spec.

## Inbox / to categorize

Add new ideas here before sorting.

## Backlog (categorized, not scheduled)

- [ ] [perf][embed] Evaluate an INT8-quantized `all-MiniLM-L6-v2` ONNX export after batched embedding lands.
- [ ] [perf][db] Add a one-shot `embedding_cache` prune for rows whose content hash does not appear in active chunks,
      only if DB growth is measured. No `last_used_at` column.

## In PRDs / active PRs

- [ ] [perf][embed] Embedding performance PRD: dynamic `[B, L]` batched embedding and content-hash vector cache.
      Merged PRD: `.tasks/prd-embedding-performance.md` (implementation pending).
- [ ] [perf][sync] Sync stat gate PRD: stat-metadata fast path and `sync --verify`.
      Open PR #10: `.tasks/prd-sync-stat-gate.md`.
- [ ] [perf][embed] `vectorBatchSize` measurement task: isolated flush benchmark, deterministic corpus, and
      end-to-end procedure. Open PR #9: `.tasks/prd-vector-batch-size.md`.

## Deferred / needs measurement

- [ ] [perf][faiss] Revisit FAISS save cadence only if profiling shows `save_ms` is a meaningful share of `embed`
      time. Keep `vectorBatchSize = 100` until the PR #9 procedure measures alternatives.
- [ ] [perf][sync] Consider sync counters for stat-gate skips vs hash checks if sync output needs more observability
      (noted in the sync stat gate PRD).

## Archived / done

- [x] [perf][parser] Markdown chunk-boundary stability: resolved; the owner's markdown chunking already keeps
      boundaries stable.
- [x] [perf][sync] FSEvents/inotify dirty-set integration: dropped; `grokdocs sync` is a one-shot offline CLI, not a
      watcher service.
