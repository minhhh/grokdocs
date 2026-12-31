package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/minhhh/grokdocs/internal/config"
	"github.com/minhhh/grokdocs/internal/project"
)

func TestRunSyncPreRun_MutuallyExclusive(t *testing.T) {
	syncAll = true
	syncCollection = "default"
	t.Cleanup(func() { syncAll = false; syncCollection = "" })

	err := runSyncPreRun()
	if err == nil {
		t.Fatal("expected error for mutually exclusive flags")
	}
}

func TestRunSyncPreRun_Valid(t *testing.T) {
	syncAll = false
	syncCollection = ""
	t.Cleanup(func() { syncAll = false; syncCollection = "" })

	err := runSyncPreRun()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunSync_DefaultCollection(t *testing.T) {
	root := t.TempDir()
	createSyncableFile(t, root)

	// Reset flags to defaults
	syncCollection = ""
	syncAll = false
	syncConcurrency = 1
	syncNoPrune = false
	t.Cleanup(func() { syncCollection = ""; syncAll = false })

	err := runSync(root)
	if err != nil {
		t.Fatalf("runSync failed: %v", err)
	}
}

func TestRunSync_NamedCollection(t *testing.T) {
	root := t.TempDir()
	createSyncableFile(t, root)

	syncCollection = "default"
	syncAll = false
	syncConcurrency = 1
	syncNoPrune = false
	t.Cleanup(func() { syncCollection = "" })

	err := runSync(root)
	if err != nil {
		t.Fatalf("runSync with collection failed: %v", err)
	}
}

func TestRunSync_AllCollections(t *testing.T) {
	root := t.TempDir()
	createSyncableFile(t, root)

	syncCollection = ""
	syncAll = true
	syncConcurrency = 1
	syncNoPrune = false
	t.Cleanup(func() { syncAll = false })

	err := runSync(root)
	if err != nil {
		t.Fatalf("runSync --all failed: %v", err)
	}
}

func TestRunSync_InvalidConcurrency(t *testing.T) {
	root := t.TempDir()

	syncConcurrency = 0
	syncCollection = ""
	syncAll = false
	syncNoPrune = true
	t.Cleanup(func() { syncConcurrency = 1 })

	err := runSync(root)
	if err == nil {
		t.Fatal("expected error for concurrency < 1")
	}
}

func TestRunSync_NonExistentRoot(t *testing.T) {
	syncCollection = ""
	syncAll = false
	syncConcurrency = 1
	syncVerify = false

	err := runSync("/nonexistent/path")
	if err == nil {
		t.Fatal("expected error for nonexistent root")
	}
}

func TestSyncCmd_VerifyFlagDefault(t *testing.T) {
	flag := syncCmd.Flags().Lookup("verify")
	if flag == nil {
		t.Fatal("expected --verify flag to be registered on syncCmd")
	}
	if flag.DefValue != "false" {
		t.Errorf("expected --verify default 'false', got %q", flag.DefValue)
	}
}

func TestRunSync_Verify(t *testing.T) {
	root := t.TempDir()
	createSyncableFile(t, root)

	introPath := filepath.Join(root, "docs", "intro.md")
	if err := os.WriteFile(introPath, []byte("# Hello\nOriginal alpha keyword."), 0644); err != nil {
		t.Fatalf("WriteFile (alpha) failed: %v", err)
	}

	syncCollection = ""
	syncAll = false
	syncConcurrency = 1
	syncNoPrune = false
	syncVerify = false
	t.Cleanup(func() { syncVerify = false })

	// 1. Initial sync indexes alpha content.
	if err := runSync(root); err != nil {
		t.Fatalf("initial runSync failed: %v", err)
	}

	// 2. Overwrite file with omega content.
	if err := os.WriteFile(introPath, []byte("# Hello\nUpdated omega keyword."), 0644); err != nil {
		t.Fatalf("WriteFile (omega) failed: %v", err)
	}

	// Capture the new file's exact stat tuple via a temporary DB without replacing alpha chunks.
	dbPath := filepath.Join(root, project.ConfigDirName, project.FTSDBFileName)
	oldDBPath := filepath.Join(root, project.ConfigDirName, "grokdocs-old.db")
	if err := os.Rename(dbPath, oldDBPath); err != nil {
		t.Fatalf("Rename db to backup failed: %v", err)
	}
	if err := runSync(root); err != nil {
		t.Fatalf("snapshot runSync failed: %v", err)
	}

	snapDB, err := project.OpenFTSDatabase(dbPath)
	if err != nil {
		t.Fatalf("OpenFTSDatabase (snapshot) failed: %v", err)
	}
	newStat, err := snapDB.GetFile("docs/intro.md")
	snapDB.Close()
	if err != nil {
		t.Fatalf("GetFile (snapshot) failed: %v", err)
	}
	if newStat.Inode == 0 && newStat.Device == 0 {
		t.Skip("platform does not provide stat metadata")
	}

	if err := os.Rename(oldDBPath, dbPath); err != nil {
		t.Fatalf("Restore old db failed: %v", err)
	}

	// 3. Forge the old DB row's stat columns with the new file's tuple while keeping the old content_hash.
	db, err := project.OpenFTSDatabase(dbPath)
	if err != nil {
		t.Fatalf("OpenFTSDatabase (old) failed: %v", err)
	}
	oldRec, err := db.GetFile("docs/intro.md")
	if err != nil {
		db.Close()
		t.Fatalf("GetFile (old) failed: %v", err)
	}
	oldRec.Size = newStat.Size
	oldRec.ModifiedAt = newStat.ModifiedAt
	oldRec.MtimeNs = newStat.MtimeNs
	oldRec.CtimeNs = newStat.CtimeNs
	oldRec.Inode = newStat.Inode
	oldRec.Device = newStat.Device
	if err := db.SaveFile(oldRec); err != nil {
		db.Close()
		t.Fatalf("SaveFile (forge tuple) failed: %v", err)
	}
	db.Close()

	// 4. Normal runSync (syncVerify=false) trusts the stat gate and keeps alpha indexed.
	syncVerify = false
	if err := runSync(root); err != nil {
		t.Fatalf("normal runSync failed: %v", err)
	}

	db, err = project.OpenFTSDatabase(dbPath)
	if err != nil {
		t.Fatalf("OpenFTSDatabase (after normal sync) failed: %v", err)
	}
	alphaBefore, err := db.SearchFTS("alpha", "default", 10)
	if err != nil {
		db.Close()
		t.Fatalf("SearchFTS alpha before verify failed: %v", err)
	}
	omegaBefore, err := db.SearchFTS("omega", "default", 10)
	db.Close()
	if err != nil {
		t.Fatalf("SearchFTS omega before verify failed: %v", err)
	}
	if len(alphaBefore) != 1 || len(omegaBefore) != 0 {
		t.Fatalf("expected alpha=1, omega=0 before --verify; got alpha=%d, omega=%d", len(alphaBefore), len(omegaBefore))
	}

	// 5. runSync with syncVerify=true bypasses the stat gate and indexes omega.
	syncVerify = true
	if err := runSync(root); err != nil {
		t.Fatalf("runSync --verify failed: %v", err)
	}

	db, err = project.OpenFTSDatabase(dbPath)
	if err != nil {
		t.Fatalf("OpenFTSDatabase (after verify sync) failed: %v", err)
	}
	defer db.Close()
	alphaAfter, err := db.SearchFTS("alpha", "default", 10)
	if err != nil {
		t.Fatalf("SearchFTS alpha after verify failed: %v", err)
	}
	omegaAfter, err := db.SearchFTS("omega", "default", 10)
	if err != nil {
		t.Fatalf("SearchFTS omega after verify failed: %v", err)
	}
	if len(alphaAfter) != 0 || len(omegaAfter) != 1 {
		t.Errorf("expected alpha=0, omega=1 after --verify; got alpha=%d, omega=%d", len(alphaAfter), len(omegaAfter))
	}
}

func createSyncableFile(t *testing.T, root string) {
	t.Helper()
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
	cfgPath := filepath.Join(proj.ConfigDir, project.ConfigFileName)
	if err := os.MkdirAll(proj.ConfigDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := proj.Config.SaveToFile(cfgPath); err != nil {
		t.Fatal(err)
	}
	proj.Close()

	docsDir := filepath.Join(root, "docs")
	if err := os.MkdirAll(docsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docsDir, "intro.md"), []byte("# Hello\nWorld."), 0644); err != nil {
		t.Fatal(err)
	}
}
