package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/minhhh/grokdocs/internal/config"
	"github.com/minhhh/grokdocs/internal/ingest"
	"github.com/minhhh/grokdocs/internal/project"
	"github.com/minhhh/grokdocs/internal/util"
	"github.com/schollz/progressbar/v3"
	"github.com/spf13/cobra"
)

	var (
		syncAll         bool
		syncCollection  string
		syncNoPrune     bool
		syncConcurrency int
		syncVerify      bool
	)

func runSyncPreRun() error {
	if syncAll && syncCollection != "" {
		return fmt.Errorf("--all and --collection flags are mutually exclusive")
	}
	return nil
}

func runSync(startDir string) error {
	if startDir == "" {
		startDir = DefaultStartDir
	}
	proj, err := project.FindProject(startDir)
	if err != nil {
		return err
	}
	if err := proj.Init(); err != nil {
		return err
	}
	defer proj.Close()

	if syncConcurrency < 1 {
		return fmt.Errorf("--concurrency must be at least 1")
	}

	var targets []string
	if syncAll {
		for name := range proj.Config.Collections {
			targets = append(targets, name)
		}
	} else if syncCollection != "" {
		project.AssertCollectionValid(proj, syncCollection)
		targets = []string{syncCollection}
	} else {
		targets = []string{config.DefaultCollectionName}
	}

	for _, coll := range targets {
		progress := util.NewGuardedChan[ingest.SyncProgress](10)
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()

			bar := progressbar.NewOptions(-1,
				progressbar.OptionSetDescription("Processing files"),
				progressbar.OptionSetWriter(os.Stderr),
				progressbar.OptionShowCount(),
				progressbar.OptionThrottle(100*time.Millisecond),
			)
			for progressUpdate := range progress.Ch() {
				switch progressUpdate.Phase {
				case "Processing":
					if progressUpdate.TotalFiles > 0 {
						bar.ChangeMax(progressUpdate.TotalFiles)
						if progressUpdate.FilesProcessed == progressUpdate.TotalFiles {
							bar.Finish()
							bar = nil
							fmt.Fprintln(os.Stderr)
						}
					}
					if bar != nil && !bar.IsFinished() {
						bar.Set(progressUpdate.FilesProcessed)
					}
				case "Embedding":
					fmt.Fprintf(os.Stderr, "Embedding %d chunks...\n", progressUpdate.TotalFiles)
				case "Pruning":
					if bar == nil {
						bar = progressbar.NewOptions(-1,
							progressbar.OptionSetDescription("Pruning files"),
							progressbar.OptionSetWriter(os.Stderr),
							progressbar.OptionShowCount(),
							progressbar.OptionThrottle(100*time.Millisecond),
						)
					}
					if progressUpdate.TotalFiles > 0 {
						bar.ChangeMax(progressUpdate.TotalFiles)
						if progressUpdate.FilesProcessed == progressUpdate.TotalFiles {
							bar.Finish()
							bar = nil
							fmt.Fprintln(os.Stderr)
						}
					}
					if bar != nil && !bar.IsFinished() {
						bar.Set(progressUpdate.FilesProcessed)
					}
				}
			}
		}()

		result, err := ingest.SyncCollection(proj, coll, progress, ingest.SyncOptions{
			Prune:       !syncNoPrune,
			Concurrency: syncConcurrency,
			Verify:      syncVerify,
		})
		progress.Close()
		wg.Wait()

		if err != nil {
			return err
		}

		absPath := filepath.Join(proj.RootPath, proj.Config.Collections[coll].Path)
		fmt.Fprintf(os.Stderr, "Synced collection %q (%s):\n", coll, absPath)
		fmt.Fprintf(os.Stderr, "  unchanged: %d\n", result.Unchanged)
		fmt.Fprintf(os.Stderr, "  added:     %d\n", result.Added)
		fmt.Fprintf(os.Stderr, "  modified:  %d\n", result.Modified)
		fmt.Fprintf(os.Stderr, "  moved:     %d\n", result.Moved)
		fmt.Fprintf(os.Stderr, "  deleted:   %d\n", result.Deleted)
	}
	return nil
}

var syncCmd = &cobra.Command{
	Use:   "sync",
	Short: "Synchronize files with the database",
	Long:  `Scan folders and synchronize files into SQLite and the FAISS index.`,
	PreRun: func(cmd *cobra.Command, args []string) {
		if err := runSyncPreRun(); err != nil {
			util.Logger.Error().Err(err).Msg("invalid flags")
			os.Exit(1)
		}
	},
	Run: func(cmd *cobra.Command, args []string) {
		if err := runSync(projectPath); err != nil {
			os.Exit(1)
		}
	},
}

func init() {
	syncCmd.Flags().BoolVar(&syncAll, "all", false, "Synchronize all configured collections")
	syncCmd.Flags().StringVarP(&syncCollection, "collection", "c", "", "Synchronize only the specified collection")
	syncCmd.Flags().BoolVar(&syncNoPrune, "no-prune", false, "Keep orphaned file records (files deleted from disk since last sync)")
	syncCmd.Flags().IntVar(&syncConcurrency, "concurrency", 1, "Number of files to process concurrently")
	syncCmd.Flags().BoolVar(&syncVerify, "verify", false, "Ignore stored stat metadata and hash every discovered file")
	rootCmd.AddCommand(syncCmd)
}
