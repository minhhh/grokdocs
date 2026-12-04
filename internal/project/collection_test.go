//go:build onnx

package project

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenCollectionVectorRequiresName(t *testing.T) {
	proj, err := NewProject(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := proj.Init(); err != nil {
		t.Fatal(err)
	}

	if _, err := proj.OpenCollectionVector("", 4); err == nil {
		t.Fatal("expected an error for an empty collection name")
	}
}

func TestOpenCollectionVectorCachesAndPersists(t *testing.T) {
	root := t.TempDir()
	proj, err := NewProject(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := proj.Init(); err != nil {
		t.Fatal(err)
	}

	vdb, err := proj.OpenCollectionVector("docs", 4)
	if err != nil {
		t.Fatalf("OpenCollectionVector failed: %v", err)
	}
	if vdb.Dim() != 4 {
		t.Fatalf("expected dim 4, got %d", vdb.Dim())
	}

	again, err := proj.OpenCollectionVector("docs", 4)
	if err != nil {
		t.Fatal(err)
	}
	if again != vdb {
		t.Error("second open should return the cached database")
	}

	if err := vdb.AddVectors([]int64{1}, []float32{1, 0, 0, 0}); err != nil {
		t.Fatalf("AddVectors failed: %v", err)
	}
	if err := vdb.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	indexPath := filepath.Join(proj.ConfigDir, CollectionIndexName("docs"))
	if _, err := os.Stat(indexPath); err != nil {
		t.Fatalf("expected collection index at %s: %v", indexPath, err)
	}

	if err := proj.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	reopened, err := NewProject(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.Init(); err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	loaded, err := reopened.OpenCollectionVector("docs", 4)
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	if loaded.Len() != 1 {
		t.Errorf("expected the saved vector to reload, got %d", loaded.Len())
	}
}

func TestVectorDatabaseEmptyOperations(t *testing.T) {
	root := t.TempDir()
	proj, err := NewProject(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := proj.Init(); err != nil {
		t.Fatal(err)
	}
	defer proj.Close()

	vdb, err := proj.OpenCollectionVector("empty", 3)
	if err != nil {
		t.Fatal(err)
	}

	if err := vdb.AddVectors(nil, nil); err != nil {
		t.Errorf("AddVectors with no data should be a no-op, got %v", err)
	}
	if err := vdb.RemoveIDs(nil); err != nil {
		t.Errorf("RemoveIDs with no ids should be a no-op, got %v", err)
	}

	ids, distances, err := vdb.Search([]float32{1, 0, 0}, 5)
	if err != nil {
		t.Errorf("Search on an empty index should not fail: %v", err)
	}
	if ids != nil || distances != nil {
		t.Errorf("Search on an empty index should return nothing, got %v %v", ids, distances)
	}

	if err := vdb.AddVectors([]int64{1, 2}, []float32{1, 0, 0, 0, 1, 0}); err != nil {
		t.Fatalf("AddVectors failed: %v", err)
	}
	if vdb.Len() != 2 {
		t.Fatalf("expected 2 vectors, got %d", vdb.Len())
	}

	if err := vdb.Reset(); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if vdb.Len() != 0 {
		t.Errorf("expected an empty index after Reset, got %d", vdb.Len())
	}
}

func TestVectorDatabaseNilIndex(t *testing.T) {
	vdb := &VectorDatabase{}
	if vdb.Dim() != 0 {
		t.Errorf("expected dim 0 for a nil index, got %d", vdb.Dim())
	}
	if vdb.Len() != 0 {
		t.Errorf("expected len 0 for a nil index, got %d", vdb.Len())
	}
	if err := vdb.Close(); err != nil {
		t.Errorf("Close on a nil index should be a no-op, got %v", err)
	}
}
