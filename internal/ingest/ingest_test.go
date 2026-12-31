package ingest

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/minhhh/grokdocs/internal/config"
	"github.com/minhhh/grokdocs/internal/parser"
	"github.com/minhhh/grokdocs/internal/project"
)

func TestFileWalking(t *testing.T) {
	// Create temp directory representing project root
	root := t.TempDir()

	// Create directories to ignore and scan
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".grokdocs"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "docs", "subdir"), 0755); err != nil {
		t.Fatal(err)
	}

	// Create dummy files
	filesToCreate := []string{
		filepath.Join(root, ".git", "config"),
		filepath.Join(root, ".grokdocs", "config.yaml"),
		filepath.Join(root, "docs", "intro.md"),
		filepath.Join(root, "docs", "subdir", "guide.markdown"),
		filepath.Join(root, "docs", "extra.txt"), // unsupported extension
	}

	for _, path := range filesToCreate {
		if err := os.WriteFile(path, []byte("content"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// Mock project
	proj, err := project.NewProject(root)
	if err != nil {
		t.Fatal(err)
	}
	proj.Config = &config.Config{
		Collections: map[string]config.CollectionConfig{
			"default": {
				Path:    "docs",
				Parsers: map[string]string{".md": "markdown", ".markdown": "markdown"},
			},
		},
	}

	db, err := proj.OpenFTS()
	if err != nil {
		t.Fatalf("OpenFTS failed: %v", err)
	}
	defer db.Close()

	if _, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1}); err != nil {
		t.Fatalf("SyncCollection failed: %v", err)
	}

	// Query DB to see which files were synced
	file1, err := db.GetFile("docs/intro.md")
	if err != nil {
		t.Errorf("expected docs/intro.md to be synced, got error: %v", err)
	} else if file1.Filename != "intro.md" {
		t.Errorf("expected filename intro.md, got %q", file1.Filename)
	}

	file2, err := db.GetFile("docs/subdir/guide.markdown")
	if err != nil {
		t.Errorf("expected docs/subdir/guide.markdown to be synced, got error: %v", err)
	} else if file2.Filename != "guide.markdown" {
		t.Errorf("expected filename guide.markdown, got %q", file2.Filename)
	}

	// Verify ignored files are not in DB
	if _, err := db.GetFile("docs/extra.txt"); err == nil {
		t.Error("docs/extra.txt should not be synced")
	}
	if _, err := db.GetFile(".git/config"); err == nil {
		t.Error(".git/config should not be synced")
	}
	if _, err := db.GetFile(".grokdocs/config.yaml"); err == nil {
		t.Error(".grokdocs/config.yaml should not be synced")
	}
}

func TestSyncAndSearchFTS(t *testing.T) {
	root := t.TempDir()

	docsDir := filepath.Join(root, "docs")
	if err := os.MkdirAll(docsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".grokdocs"), 0755); err != nil {
		t.Fatal(err)
	}

	introPath := filepath.Join(docsDir, "intro.md")
	introContent := `# Welcome to Grokdocs

This is the introductory documentation page for grokdocs.
We hope you enjoy searching locally and offline.
`
	if err := os.WriteFile(introPath, []byte(introContent), 0644); err != nil {
		t.Fatal(err)
	}

	proj, err := project.NewProject(root)
	if err != nil {
		t.Fatal(err)
	}
	proj.Config = &config.Config{
		Collections: map[string]config.CollectionConfig{
			"default": {
				Path:    "docs",
				Parsers: map[string]string{".md": "markdown", ".markdown": "markdown"},
			},
		},
	}

	db, err := proj.OpenFTS()
	if err != nil {
		t.Fatalf("OpenFTS failed: %v", err)
	}
	defer db.Close()

	// Initial sync
	if _, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1}); err != nil {
		t.Fatalf("SyncCollection failed: %v", err)
	}

	// Search verification
	results, err := db.SearchFTS("offline", "default", 10)
	if err != nil {
		t.Fatalf("SearchFTS failed: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected exactly 1 search match, got %d", len(results))
	}
	if !strings.Contains(results[0].Snippet, "offline") {
		t.Errorf("expected snippet to contain 'offline', got: %q", results[0].Snippet)
	}

	// Verification of file update and incremental sync
	updatedIntroContent := `# Welcome to Grokdocs

This is the updated introductory page.
We have replaced the word and added remote.
`
	if err := os.WriteFile(introPath, []byte(updatedIntroContent), 0644); err != nil {
		t.Fatal(err)
	}

	// Artificially advance modification time to ensure change detection registers the update
	futureTime := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(introPath, futureTime, futureTime); err != nil {
		t.Fatal(err)
	}

	if _, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1}); err != nil {
		t.Fatalf("SyncCollection failed: %v", err)
	}

	// Search for old keyword should return 0 results
	oldResults, err := db.SearchFTS("offline", "default", 10)
	if err != nil {
		t.Fatalf("SearchFTS failed: %v", err)
	}
	if len(oldResults) != 0 {
		t.Errorf("expected 0 matches for 'offline' after update, got %d", len(oldResults))
	}

	// Search for new keyword should succeed
	newResults, err := db.SearchFTS("remote", "default", 10)
	if err != nil {
		t.Fatalf("SearchFTS failed: %v", err)
	}
	if len(newResults) != 1 {
		t.Errorf("expected 1 match for 'remote' after update, got %d", len(newResults))
	}

	// Verification of file deletion
	if err := os.Remove(introPath); err != nil {
		t.Fatal(err)
	}

	if _, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1}); err != nil {
		t.Fatalf("SyncCollection failed: %v", err)
	}

	// Search for any keyword should return 0 results
	deletedResults, err := db.SearchFTS("remote", "default", 10)
	if err != nil {
		t.Fatalf("SearchFTS failed: %v", err)
	}
	if len(deletedResults) != 0 {
		t.Errorf("expected 0 matches after document deletion, got %d", len(deletedResults))
	}
}

func TestSyncCollectionWithFileFiltering(t *testing.T) {
	root := t.TempDir()

	docsDir := filepath.Join(root, "docs")
	if err := os.MkdirAll(docsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".grokdocs"), 0755); err != nil {
		t.Fatal(err)
	}

	files := map[string]string{
		filepath.Join(docsDir, "intro.md"):    "# Intro\nWelcome.",
		filepath.Join(docsDir, "guide.md"):    "# Guide\nFollow along.",
		filepath.Join(docsDir, "api.md"):      "# API\nReference docs.",
		filepath.Join(docsDir, "notes.txt"):   "Just some notes.",
		filepath.Join(docsDir, "README.md"):   "# Readme\nTop-level.",
	}
	for path, content := range files {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	proj, err := project.NewProject(root)
	if err != nil {
		t.Fatal(err)
	}
	proj.Config = &config.Config{
		Collections: map[string]config.CollectionConfig{
			"default": {
				Path:    "docs",
				Parsers: map[string]string{".md": "markdown"},
				Files:   []string{"README.md"},
				Include: []string{"*.md"},
				Exclude: []string{"api.md"},
			},
		},
	}

	db, err := proj.OpenFTS()
	if err != nil {
		t.Fatalf("OpenFTS failed: %v", err)
	}
	defer db.Close()

	if _, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1}); err != nil {
		t.Fatalf("SyncCollection failed: %v", err)
	}

	// files is set, so files+include are merged, exclude is ignored
	// Expected: README.md (in files), intro.md, guide.md, api.md (all *.md via include)
	// notes.txt excluded (not .md)
	for name, shouldExist := range map[string]bool{
		"docs/README.md": true,
		"docs/intro.md":  true,
		"docs/guide.md":  true,
		"docs/api.md":    true,  // exclude is ignored because files is set
		"docs/notes.txt": false,
	} {
		_, err := db.GetFile(name)
		if shouldExist && err != nil {
			t.Errorf("expected %s to be synced, got error: %v", name, err)
		}
		if !shouldExist && err == nil {
			t.Errorf("expected %s to NOT be synced", name)
		}
	}
}

func TestParserResolutionAndPrecedence(t *testing.T) {
	cfg := &config.Config{
		Collections: map[string]config.CollectionConfig{
			"default": {
				Path: ".",
				Parsers: map[string]string{
					"hello.md": "hello-parser",
					".md":      "markdown",
					".rfc.md":  "rfc-parser",
					"*.js":     "javascript-parser",
				},
			},
		},
	}

	// 1. Specific filename takes highest priority
	pName, ok := parser.ResolveParserName(cfg, "default", "path/to/hello.md")
	if !ok || pName != "hello-parser" {
		t.Errorf("expected hello-parser, got %s (ok=%t)", pName, ok)
	}

	// 2. Complex extension matches next
	pName, ok = parser.ResolveParserName(cfg, "default", "path/to/doc.rfc.md")
	if !ok || pName != "rfc-parser" {
		t.Errorf("expected rfc-parser, got %s (ok=%t)", pName, ok)
	}

	// 3. Simple extension matches next
	pName, ok = parser.ResolveParserName(cfg, "default", "path/to/other.md")
	if !ok || pName != "markdown" {
		t.Errorf("expected markdown, got %s (ok=%t)", pName, ok)
	}

	// 4. Wildcard/glob pattern matches
	pName, ok = parser.ResolveParserName(cfg, "default", "path/to/script.js")
	if !ok || pName != "javascript-parser" {
		t.Errorf("expected javascript-parser, got %s (ok=%t)", pName, ok)
	}

	// 5. Unmatched file falls back to default parser mapping
	pName, ok = parser.ResolveParserName(cfg, "default", "path/to/style.css")
	if !ok || pName != "chunkx" {
		t.Errorf("expected chunkx, got %s (ok=%t)", pName, ok)
	}
}

func TestSyncSkipsUnchangedFile(t *testing.T) {
	root := t.TempDir()

	docsDir := filepath.Join(root, "docs")
	if err := os.MkdirAll(docsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".grokdocs"), 0755); err != nil {
		t.Fatal(err)
	}

	introPath := filepath.Join(docsDir, "intro.md")
	introContent := "# Welcome\nContent here."
	if err := os.WriteFile(introPath, []byte(introContent), 0644); err != nil {
		t.Fatal(err)
	}

	proj, err := project.NewProject(root)
	if err != nil {
		t.Fatal(err)
	}
	proj.Config = &config.Config{
		Collections: map[string]config.CollectionConfig{
			"default": {
				Path:    "docs",
				Parsers: map[string]string{".md": "markdown"},
			},
		},
	}

	db, err := proj.OpenFTS()
	if err != nil {
		t.Fatalf("OpenFTS failed: %v", err)
	}
	defer db.Close()

	// First sync — ingests the file
	if _, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1}); err != nil {
		t.Fatalf("first SyncCollection failed: %v", err)
	}

	fileBefore, err := db.GetFile("docs/intro.md")
	if err != nil {
		t.Fatalf("expected file after first sync: %v", err)
	}

	// Second sync — mtime matches, should hit mtime-skip branch
	if _, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1}); err != nil {
		t.Fatalf("second SyncCollection failed: %v", err)
	}

	fileAfter, err := db.GetFile("docs/intro.md")
	if err != nil {
		t.Fatalf("expected file after second sync: %v", err)
	}

	// mtime must be unchanged (skip path doesn't touch the record)
	if fileBefore.ModifiedAt != fileAfter.ModifiedAt {
		t.Errorf("mtime changed after skip-sync: before=%d after=%d", fileBefore.ModifiedAt, fileAfter.ModifiedAt)
	}

	// Exactly one file record
	var count int
	if err := db.DB().QueryRow("SELECT COUNT(*) FROM files").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("expected 1 file record, got %d", count)
	}
}

func TestSyncCollectionResult(t *testing.T) {
	root := t.TempDir()

	docsDir := filepath.Join(root, "docs")
	if err := os.MkdirAll(docsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".grokdocs"), 0755); err != nil {
		t.Fatal(err)
	}

	writeFile(t, root, "docs/intro.md", "# Intro\nSame content")
	writeFile(t, root, "docs/guide.md", "# Guide\nOld content")
	writeFile(t, root, "docs/old-moved.md", "# Moved\nContent that will move")
	writeFile(t, root, "docs/config.md", "# Config\nWill be deleted")

	proj, err := project.NewProject(root)
	if err != nil {
		t.Fatal(err)
	}
	proj.Config = &config.Config{
		Collections: map[string]config.CollectionConfig{
			"default": {
				Path:    "docs",
				Parsers: map[string]string{".md": "markdown"},
			},
		},
	}

	// First sync — ingest all 4 files
	if _, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1}); err != nil {
		t.Fatalf("first SyncCollection failed: %v", err)
	}

	// Modify guide.md
	if err := os.WriteFile(filepath.Join(docsDir, "guide.md"), []byte("# Guide\nUpdated content"), 0644); err != nil {
		t.Fatal(err)
	}

	// Advance mtime for the modified file to ensure change detection
	futureTime := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(docsDir, "guide.md"), futureTime, futureTime); err != nil {
		t.Fatal(err)
	}

	// Delete old-moved.md and config.md
	if err := os.Remove(filepath.Join(docsDir, "old-moved.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(docsDir, "config.md")); err != nil {
		t.Fatal(err)
	}

	// Create moved.md with identical content to old-moved.md (same hash — counted as moved, not added)
	writeFile(t, root, "docs/moved.md", "# Moved\nContent that will move")

	// Create newfile.md with truly new content (counted as added)
	writeFile(t, root, "docs/newfile.md", "# New file\nBrand new content")

	// intro.md is untouched — unchanged

	// Second sync
	result, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1})
	if err != nil {
		t.Fatalf("second SyncCollection failed: %v", err)
	}

	if result.Unchanged != 1 {
		t.Errorf("expected 1 unchanged, got %d", result.Unchanged)
	}
	if result.Added != 1 {
		t.Errorf("expected 1 added, got %d", result.Added)
	}
	if result.Modified != 1 {
		t.Errorf("expected 1 modified, got %d", result.Modified)
	}
	if result.Moved != 1 {
		t.Errorf("expected 1 moved, got %d", result.Moved)
	}
	if result.Deleted != 1 {
		t.Errorf("expected 1 deleted, got %d", result.Deleted)
	}
}

func TestSyncCollectionExcludesPreviouslySyncedFile(t *testing.T) {
	root := t.TempDir()

	docsDir := filepath.Join(root, "docs")
	if err := os.MkdirAll(docsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".grokdocs"), 0755); err != nil {
		t.Fatal(err)
	}

	writeFile(t, root, "docs/intro.md", "# Intro\nWelcome.")
	writeFile(t, root, "docs/guide.md", "# Guide\nFollow along.")
	writeFile(t, root, "docs/old-api.md", "# Old API\nDeprecated.")

	proj, err := project.NewProject(root)
	if err != nil {
		t.Fatal(err)
	}
	proj.Config = &config.Config{
		Collections: map[string]config.CollectionConfig{
			"default": {
				Path:    "docs",
				Parsers: map[string]string{".md": "markdown"},
				Include: []string{"*.md"},
			},
		},
	}

	db, err := proj.OpenFTS()
	if err != nil {
		t.Fatalf("OpenFTS failed: %v", err)
	}
	defer db.Close()

	// First sync — all 3 .md files included
	firstResult, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1})
	if err != nil {
		t.Fatalf("first SyncCollection failed: %v", err)
	}

	if firstResult.Added != 3 {
		t.Errorf("expected 3 added on first sync, got %d", firstResult.Added)
	}
	if firstResult.Unchanged != 0 {
		t.Errorf("expected 0 unchanged on first sync, got %d", firstResult.Unchanged)
	}

	for _, name := range []string{"docs/intro.md", "docs/guide.md", "docs/old-api.md"} {
		if _, err := db.GetFile(name); err != nil {
			t.Errorf("expected %s to be synced after first sync: %v", name, err)
		}
	}

	var docCountBefore int
	if err := db.DB().QueryRow("SELECT COUNT(*) FROM documents").Scan(&docCountBefore); err != nil {
		t.Fatal(err)
	}

	// Collect chunk IDs for old-api.md to verify vector removal later
	var oldAPIDocID int64
	if err := db.DB().QueryRow("SELECT id FROM documents WHERE slug = 'default--docs--old-api-md'").Scan(&oldAPIDocID); err != nil {
		t.Fatalf("failed to find document for old-api.md: %v", err)
	}
	rows, err := db.DB().Query("SELECT id FROM chunks WHERE document_id = ?", oldAPIDocID)
	if err != nil {
		t.Fatal(err)
	}
	var oldChunkIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		oldChunkIDs = append(oldChunkIDs, id)
	}
	rows.Close()

	vdb, vdbErr := proj.OpenCollectionVector("default", 384)
	var vdbLenBefore int64
	if vdbErr == nil {
		vdbLenBefore = vdb.Len()
	}

	// Change config to exclude old-api.md
	proj.Config.Collections["default"] = config.CollectionConfig{
		Path:    "docs",
		Parsers: map[string]string{".md": "markdown"},
		Include: []string{"*.md"},
		Exclude: []string{"old-api.md"},
	}

	// Second sync with prune — old-api.md should be removed
	secondResult, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1})
	if err != nil {
		t.Fatalf("second SyncCollection failed: %v", err)
	}

	if secondResult.Deleted != 1 {
		t.Errorf("expected 1 deleted, got %d", secondResult.Deleted)
	}
	if secondResult.Added != 0 {
		t.Errorf("expected 0 added, got %d", secondResult.Added)
	}
	if secondResult.Unchanged != 2 {
		t.Errorf("expected 2 unchanged, got %d", secondResult.Unchanged)
	}

	// Verify excluded file record is gone
	if _, err := db.GetFile("docs/old-api.md"); err == nil {
		t.Error("expected old-api.md to be deleted from DB after config change")
	}

	// Verify remaining files still exist
	for _, name := range []string{"docs/intro.md", "docs/guide.md"} {
		if _, err := db.GetFile(name); err != nil {
			t.Errorf("expected %s to still exist: %v", name, err)
		}
	}

	// Verify documents were cleaned up
	var docCountAfter int
	if err := db.DB().QueryRow("SELECT COUNT(*) FROM documents").Scan(&docCountAfter); err != nil {
		t.Fatal(err)
	}
	if docCountAfter >= docCountBefore {
		t.Errorf("expected document count to decrease after pruning excluded file, before=%d after=%d", docCountBefore, docCountAfter)
	}

	// Verify chunks for the excluded file are gone
	var chunkCount int
	if err := db.DB().QueryRow(`SELECT COUNT(*) FROM chunks WHERE slug LIKE 'default--docs--old-api-md%'`).Scan(&chunkCount); err != nil {
		t.Fatal(err)
	}
	if chunkCount != 0 {
		t.Errorf("expected 0 chunks for excluded file, got %d", chunkCount)
	}

	// Verify vectors for the excluded file are removed from FAISS
	if vdbErr == nil {
		if vdb.Len() > 0 {
			// Search for a vector that belonged to old-api.md — it should still
			// return results (just different ones), but the old IDs must be gone.
			// The simplest check: total vector count decreased by number of chunks removed.
			expectedVectors := vdbLenBefore - int64(len(oldChunkIDs))
			if vdb.Len() != expectedVectors {
				t.Errorf("expected %d vectors after pruning (was %d, removed %d), got %d",
					expectedVectors, vdbLenBefore, len(oldChunkIDs), vdb.Len())
			}
		} else {
			t.Log("vector DB is empty — vector ingestion likely unavailable, skipping FAISS verification")
		}
	} else {
		t.Logf("no per-collection vector DB — skipping FAISS verification: %v", vdbErr)
	}
}

func TestSyncCollectionCollectionNotFound(t *testing.T) {
	root := t.TempDir()
	proj, err := project.NewProject(root)
	if err != nil {
		t.Fatal(err)
	}
	proj.Config = &config.Config{
		Collections: map[string]config.CollectionConfig{
			"default": {Path: "docs", Parsers: map[string]string{".md": "markdown"}},
		},
	}

	_, err = SyncCollection(proj, "nonexistent-collection", nil, SyncOptions{Prune: true, Concurrency: 1})
	if err == nil {
		t.Fatal("expected error for nonexistent collection")
	}
	if err.Error() != "collection not found" {
		t.Errorf("expected 'collection not found', got %v", err)
	}
}

func TestSyncCollectionPathIsFile(t *testing.T) {
	root := t.TempDir()

	filePath := filepath.Join(root, "blocker.txt")
	if err := os.WriteFile(filePath, []byte("not a dir"), 0644); err != nil {
		t.Fatal(err)
	}

	proj, err := project.NewProject(root)
	if err != nil {
		t.Fatal(err)
	}
	proj.Config = &config.Config{
		Collections: map[string]config.CollectionConfig{
			"default": {Path: "blocker.txt", Parsers: map[string]string{".txt": "chunkx"}},
		},
	}

	_, err = SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1})
	if err == nil {
		t.Fatal("expected error when collection path is a file")
	}
	if err.Error() != "collection path is not a directory" {
		t.Errorf("expected 'collection path is not a directory', got %v", err)
	}
}

func TestSyncCollectionPathDoesNotExist(t *testing.T) {
	root := t.TempDir()

	proj, err := project.NewProject(root)
	if err != nil {
		t.Fatal(err)
	}
	proj.Config = &config.Config{
		Collections: map[string]config.CollectionConfig{
			"default": {Path: "nonexistent-dir", Parsers: map[string]string{".md": "markdown"}},
		},
	}

	_, err = SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1})
	if err == nil {
		t.Fatal("expected error for nonexistent collection path")
	}
}

func TestSyncStatGate_UnchangedFastPath(t *testing.T) {
	proj, db, absPath := setupSingleFileSyncProject(t, "docs/intro.md", "# Welcome\nUnchanged content.")

	res1, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1})
	if err != nil {
		t.Fatalf("first SyncCollection failed: %v", err)
	}
	if res1.Added != 1 || res1.Unchanged != 0 {
		t.Fatalf("expected 1 added, 0 unchanged; got %+v", res1)
	}

	fileBefore, err := db.GetFile("docs/intro.md")
	if err != nil {
		t.Fatalf("GetFile after first sync failed: %v", err)
	}
	chunksBefore := mustChunkIDsForFile(t, db, "docs/intro.md")
	if len(chunksBefore) == 0 {
		t.Fatal("expected at least 1 chunk after first sync")
	}

	info, meta := mustStatTuple(t, absPath)
	if fileBefore.Size != info.Size() || fileBefore.MtimeNs != meta.MtimeNs ||
		fileBefore.CtimeNs != meta.CtimeNs || fileBefore.Inode != meta.Inode || fileBefore.Device != meta.Device {
		t.Fatalf("stored stat tuple mismatch after first sync: db=%+v stat=(size=%d %+v)", fileBefore, info.Size(), meta)
	}

	res2, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1})
	if err != nil {
		t.Fatalf("second SyncCollection failed: %v", err)
	}
	if res2.Unchanged != 1 || res2.Added != 0 || res2.Modified != 0 {
		t.Errorf("expected 1 unchanged on second sync, got %+v", res2)
	}

	fileAfter, err := db.GetFile("docs/intro.md")
	if err != nil {
		t.Fatalf("GetFile after second sync failed: %v", err)
	}
	if *fileBefore != *fileAfter {
		t.Errorf("file record changed on unchanged fast path:\nbefore: %+v\nafter:  %+v", fileBefore, fileAfter)
	}

	chunksAfter := mustChunkIDsForFile(t, db, "docs/intro.md")
	if !reflect.DeepEqual(chunksBefore, chunksAfter) {
		t.Errorf("chunk IDs changed on unchanged fast path: before=%v after=%v", chunksBefore, chunksAfter)
	}
}

func TestSyncStatGate_MetadataOnlyChtimes(t *testing.T) {
	proj, db, absPath := setupSingleFileSyncProject(t, "docs/intro.md", "# Welcome\nSame content across chtimes.")

	if _, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1}); err != nil {
		t.Fatalf("first SyncCollection failed: %v", err)
	}

	fileBefore, err := db.GetFile("docs/intro.md")
	if err != nil {
		t.Fatalf("GetFile before chtimes failed: %v", err)
	}
	chunksBefore := mustChunkIDsForFile(t, db, "docs/intro.md")

	newTime := time.Date(2035, 6, 15, 12, 0, 0, 123456000, time.UTC)
	if err := os.Chtimes(absPath, newTime, newTime); err != nil {
		t.Fatalf("Chtimes failed: %v", err)
	}

	info, wantMeta := mustStatTuple(t, absPath)
	if wantMeta.MtimeNs == fileBefore.MtimeNs {
		t.Fatal("expected os.Chtimes to change mtime_ns")
	}

	res, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1})
	if err != nil {
		t.Fatalf("second SyncCollection failed: %v", err)
	}
	if res.Unchanged != 1 || res.Modified != 0 || res.Added != 0 {
		t.Errorf("expected 1 unchanged after chtimes, got %+v", res)
	}

	fileAfter, err := db.GetFile("docs/intro.md")
	if err != nil {
		t.Fatalf("GetFile after chtimes failed: %v", err)
	}
	if fileAfter.ModifiedAt != info.ModTime().Unix() || fileAfter.MtimeNs != wantMeta.MtimeNs ||
		fileAfter.CtimeNs != wantMeta.CtimeNs || fileAfter.Inode != wantMeta.Inode || fileAfter.Device != wantMeta.Device {
		t.Errorf("expected stored tuple to be updated after chtimes: got=%+v want=(mtime=%d %+v)", fileAfter, info.ModTime().Unix(), wantMeta)
	}
	if fileAfter.ContentHash != fileBefore.ContentHash {
		t.Errorf("content hash changed unexpectedly: before=%q after=%q", fileBefore.ContentHash, fileAfter.ContentHash)
	}

	chunksAfter := mustChunkIDsForFile(t, db, "docs/intro.md")
	if !reflect.DeepEqual(chunksBefore, chunksAfter) {
		t.Errorf("chunk IDs should stay unchanged on metadata-only chtimes: before=%v after=%v", chunksBefore, chunksAfter)
	}
}

func TestSyncStatGate_HashMatchAfterChmod(t *testing.T) {
	proj, db, absPath := setupSingleFileSyncProject(t, "docs/intro.md", "# Welcome\nSame content across chmod.")

	if _, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1}); err != nil {
		t.Fatalf("first SyncCollection failed: %v", err)
	}

	fileBefore, err := db.GetFile("docs/intro.md")
	if err != nil {
		t.Fatalf("GetFile before chmod failed: %v", err)
	}
	chunksBefore := mustChunkIDsForFile(t, db, "docs/intro.md")

	if err := os.Chmod(absPath, 0600); err != nil {
		t.Fatalf("Chmod failed: %v", err)
	}

	_, wantMeta := mustStatTuple(t, absPath)

	res, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1})
	if err != nil {
		t.Fatalf("second SyncCollection failed: %v", err)
	}
	if res.Unchanged != 1 || res.Modified != 0 || res.Added != 0 {
		t.Errorf("expected 1 unchanged after chmod, got %+v", res)
	}

	fileAfter, err := db.GetFile("docs/intro.md")
	if err != nil {
		t.Fatalf("GetFile after chmod failed: %v", err)
	}
	if fileAfter.CtimeNs != wantMeta.CtimeNs || fileAfter.MtimeNs != wantMeta.MtimeNs ||
		fileAfter.Inode != wantMeta.Inode || fileAfter.Device != wantMeta.Device {
		t.Errorf("expected stored tuple to match after chmod: got=%+v want=%+v", fileAfter, wantMeta)
	}
	if fileAfter.ContentHash != fileBefore.ContentHash {
		t.Errorf("content hash changed unexpectedly after chmod: before=%q after=%q", fileBefore.ContentHash, fileAfter.ContentHash)
	}

	chunksAfter := mustChunkIDsForFile(t, db, "docs/intro.md")
	if !reflect.DeepEqual(chunksBefore, chunksAfter) {
		t.Errorf("chunk IDs should stay unchanged on chmod hash-match: before=%v after=%v", chunksBefore, chunksAfter)
	}
}

func TestSyncStatGate_StaleTupleAndVerify(t *testing.T) {
	proj, db, absPath := setupSingleFileSyncProject(t, "docs/intro.md", "# Welcome\nOriginal alpha keyword.")

	if _, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1}); err != nil {
		t.Fatalf("first SyncCollection failed: %v", err)
	}

	oldRecord, err := db.GetFile("docs/intro.md")
	if err != nil {
		t.Fatalf("GetFile after first sync failed: %v", err)
	}

	// Overwrite file content on disk with new text.
	newContent := "# Welcome\nUpdated omega keyword."
	if err := os.WriteFile(absPath, []byte(newContent), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	// Forge the DB row's stat tuple to match the modified file while keeping the old content_hash.
	info, currentMeta := mustStatTuple(t, absPath)
	oldRecord.Size = info.Size()
	oldRecord.ModifiedAt = info.ModTime().Unix()
	oldRecord.MtimeNs = currentMeta.MtimeNs
	oldRecord.CtimeNs = currentMeta.CtimeNs
	oldRecord.Inode = currentMeta.Inode
	oldRecord.Device = currentMeta.Device
	if err := db.SaveFile(oldRecord); err != nil {
		t.Fatalf("SaveFile (forge tuple) failed: %v", err)
	}

	// Normal sync (Verify: false) trusts the matching stat tuple and reports Unchanged.
	resNormal, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1, Verify: false})
	if err != nil {
		t.Fatalf("normal SyncCollection failed: %v", err)
	}
	if resNormal.Unchanged != 1 || resNormal.Modified != 0 {
		t.Errorf("expected normal sync to skip via stat gate (1 unchanged, 0 modified), got %+v", resNormal)
	}

	omegaBeforeVerify, err := db.SearchFTS("omega", "default", 10)
	if err != nil {
		t.Fatalf("SearchFTS before verify failed: %v", err)
	}
	if len(omegaBeforeVerify) != 0 {
		t.Errorf("expected 0 matches for 'omega' before --verify, got %d", len(omegaBeforeVerify))
	}

	// Sync with Verify: true bypasses the stat gate, hashes the file, detects Modified, and indexes new content.
	resVerify, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1, Verify: true})
	if err != nil {
		t.Fatalf("verify SyncCollection failed: %v", err)
	}
	if resVerify.Modified != 1 || resVerify.Unchanged != 0 {
		t.Errorf("expected verify sync to detect modification (1 modified, 0 unchanged), got %+v", resVerify)
	}

	omegaAfterVerify, err := db.SearchFTS("omega", "default", 10)
	if err != nil {
		t.Fatalf("SearchFTS for 'omega' after verify failed: %v", err)
	}
	if len(omegaAfterVerify) != 1 {
		t.Errorf("expected 1 match for 'omega' after verify, got %d", len(omegaAfterVerify))
	}

	alphaAfterVerify, err := db.SearchFTS("alpha", "default", 10)
	if err != nil {
		t.Fatalf("SearchFTS for 'alpha' after verify failed: %v", err)
	}
	if len(alphaAfterVerify) != 0 {
		t.Errorf("expected 0 matches for 'alpha' after verify, got %d", len(alphaAfterVerify))
	}

	// Subsequent Verify: true on the now-unchanged file returns Unchanged and leaves metadata/chunks intact.
	recBeforeSecondVerify, err := db.GetFile("docs/intro.md")
	if err != nil {
		t.Fatalf("GetFile before second verify failed: %v", err)
	}
	chunksBeforeSecondVerify := mustChunkIDsForFile(t, db, "docs/intro.md")
	resVerifyAgain, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1, Verify: true})
	if err != nil {
		t.Fatalf("second verify SyncCollection failed: %v", err)
	}
	if resVerifyAgain.Unchanged != 1 || resVerifyAgain.Modified != 0 {
		t.Errorf("expected 1 unchanged on second verify, got %+v", resVerifyAgain)
	}
	recAfterSecondVerify, err := db.GetFile("docs/intro.md")
	if err != nil {
		t.Fatalf("GetFile after second verify failed: %v", err)
	}
	if *recBeforeSecondVerify != *recAfterSecondVerify {
		t.Errorf("file record changed on unchanged verify:\nbefore: %+v\nafter:  %+v", recBeforeSecondVerify, recAfterSecondVerify)
	}
	chunksAfterSecondVerify := mustChunkIDsForFile(t, db, "docs/intro.md")
	if !reflect.DeepEqual(chunksBeforeSecondVerify, chunksAfterSecondVerify) {
		t.Errorf("chunk IDs changed on unchanged verify: before=%v after=%v", chunksBeforeSecondVerify, chunksAfterSecondVerify)
	}
}

func TestSyncStatGate_LegacyRowZeroMetadata(t *testing.T) {
	proj, db, absPath := setupSingleFileSyncProject(t, "docs/intro.md", "# Legacy\nMigrated row content.")

	if _, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1}); err != nil {
		t.Fatalf("first SyncCollection failed: %v", err)
	}

	chunksBefore := mustChunkIDsForFile(t, db, "docs/intro.md")

	// Simulate a row migrated from an older schema with zero stat metadata.
	rec, err := db.GetFile("docs/intro.md")
	if err != nil {
		t.Fatalf("GetFile failed: %v", err)
	}
	rec.MtimeNs = 0
	rec.CtimeNs = 0
	rec.Inode = 0
	rec.Device = 0
	if err := db.SaveFile(rec); err != nil {
		t.Fatalf("SaveFile (zero metadata) failed: %v", err)
	}

	// Second sync: missing metadata forces one hash, matches hash, populates metadata, keeps chunks.
	res2, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1})
	if err != nil {
		t.Fatalf("second SyncCollection failed: %v", err)
	}
	if res2.Unchanged != 1 || res2.Modified != 0 || res2.Added != 0 {
		t.Errorf("expected 1 unchanged for legacy row hash-match, got %+v", res2)
	}

	_, wantMeta := mustStatTuple(t, absPath)
	populated, err := db.GetFile("docs/intro.md")
	if err != nil {
		t.Fatalf("GetFile after legacy sync failed: %v", err)
	}
	if !hasUsableStatMetadata(populated) {
		t.Fatalf("expected usable stat metadata after legacy sync, got %+v", populated)
	}
	if populated.MtimeNs != wantMeta.MtimeNs || populated.CtimeNs != wantMeta.CtimeNs ||
		populated.Inode != wantMeta.Inode || populated.Device != wantMeta.Device {
		t.Errorf("expected populated stat tuple to match file: got=%+v want=%+v", populated, wantMeta)
	}

	chunksAfterSecond := mustChunkIDsForFile(t, db, "docs/intro.md")
	if !reflect.DeepEqual(chunksBefore, chunksAfterSecond) {
		t.Errorf("chunk IDs should stay unchanged after legacy row hash-match: before=%v after=%v", chunksBefore, chunksAfterSecond)
	}

	// Third sync: now has usable metadata and takes the stat fast path.
	res3, err := SyncCollection(proj, "default", nil, SyncOptions{Prune: true, Concurrency: 1})
	if err != nil {
		t.Fatalf("third SyncCollection failed: %v", err)
	}
	if res3.Unchanged != 1 || res3.Modified != 0 || res3.Added != 0 {
		t.Errorf("expected 1 unchanged on third sync (stat path), got %+v", res3)
	}

	chunksAfterThird := mustChunkIDsForFile(t, db, "docs/intro.md")
	if !reflect.DeepEqual(chunksBefore, chunksAfterThird) {
		t.Errorf("chunk IDs changed on third sync: before=%v after=%v", chunksBefore, chunksAfterThird)
	}
}

// helpers

func setupSingleFileSyncProject(t *testing.T, relPath, content string) (*project.Project, *project.FTSDatabase, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".grokdocs"), 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, relPath, content)

	proj, err := project.NewProject(root)
	if err != nil {
		t.Fatal(err)
	}
	proj.Config = &config.Config{
		Collections: map[string]config.CollectionConfig{
			"default": {
				Path:    "docs",
				Parsers: map[string]string{".md": "markdown"},
			},
		},
	}

	db, err := proj.OpenFTS()
	if err != nil {
		t.Fatalf("OpenFTS failed: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	return proj, db, filepath.Join(root, relPath)
}

func mustChunkIDsForFile(t *testing.T, db *project.FTSDatabase, relPath string) []int64 {
	t.Helper()
	rec, err := db.GetFile(relPath)
	if err != nil {
		t.Fatalf("GetFile(%q) failed: %v", relPath, err)
	}
	ids, err := db.GetChunkIDsByFileID(rec.ID)
	if err != nil {
		t.Fatalf("GetChunkIDsByFileID(%d) failed: %v", rec.ID, err)
	}
	return ids
}

func mustStatTuple(t *testing.T, absPath string) (os.FileInfo, statMetadata) {
	t.Helper()
	info, err := os.Stat(absPath)
	if err != nil {
		t.Fatalf("os.Stat(%q) failed: %v", absPath, err)
	}
	meta, ok := extractStatMetadata(info)
	if !ok {
		t.Skip("platform does not provide stat metadata")
	}
	return info, meta
}

func collectWalkResultsWithFilter(t *testing.T, root string, filter *fileFilter) []WalkResult {
	t.Helper()
	var results []WalkResult
	for r := range walkFiles(context.Background(), root, filter) {
		results = append(results, r)
	}
	return results
}

func writeFile(t *testing.T, root, relPath, content string) {
	t.Helper()
	path := filepath.Join(root, relPath)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}
