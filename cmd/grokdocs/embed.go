package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/minhhh/grokdocs/internal/config"
	"github.com/minhhh/grokdocs/internal/ingest"
	"github.com/minhhh/grokdocs/internal/project"
	"github.com/minhhh/grokdocs/internal/util"
	"github.com/schollz/progressbar/v3"
	"github.com/spf13/cobra"
)

var (
	embedAll         bool
	embedCollection  string
	embedConcurrency int
	embedNoPrune     bool
	embedRebuild     bool
)

// embedCollectionFn is set by onnx-enabled builds; nil otherwise.
var embedCollectionFn func(ctx context.Context, proj *project.Project, db *project.FTSDatabase, collection string, chunkIDs []int64, textContents []string, concurrency int, rebuild bool, progress *util.GuardedChan[ingest.SyncProgress]) (int, error)

// pruneOrphansFn is set by onnx-enabled builds; nil otherwise.
var pruneOrphansFn func(proj *project.Project, db *project.FTSDatabase, orphans []project.VectorChunkOrphan) error

func runEmbed(startDir string) error {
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

	if embedCollectionFn == nil {
		return fmt.Errorf("embedding unavailable (compile with -tags onnx)")
	}

	if embedConcurrency < 1 {
		return fmt.Errorf("--concurrency must be at least 1")
	}

	// Install signal handlers BEFORE any CGo init, so SIGINT/TERM/TSTP
	// are caught even during ONNX model loading.
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGTSTP)
	defer cancel()

	// Kill previous process or running process if any
	pidPath := filepath.Join(proj.ConfigDir, "embed.pid")
	killPreviousEmbed(pidPath)

	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())), 0644); err != nil {
		return fmt.Errorf("write pid file: %w", err)
	}
	defer os.Remove(pidPath)

	// Load ONNX runtime session
	if err := initEmbedder(); err != nil {
		return err
	}
	defer closeEmbedder()

	var targets []string
	if embedAll {
		for name := range proj.Config.Collections {
			targets = append(targets, name)
		}
	} else if embedCollection != "" {
		project.AssertCollectionValid(proj, embedCollection)
		targets = []string{embedCollection}
	} else {
		targets = []string{config.DefaultCollectionName}
	}

	db, err := proj.OpenFTS()
	if err != nil {
		return err
	}

	// Embed the collections in targets
	for _, coll := range targets {
		rows, err := db.DB().Query(`
			SELECT c.id, c.text_content
			FROM chunks c
			JOIN documents d ON c.document_id = d.id
			WHERE d.collection = ?`, coll)
		if err != nil {
			return err
		}

		var allIDs []int64
		var allTexts []string
		for rows.Next() {
			var id int64
			var text string
			if err := rows.Scan(&id, &text); err != nil {
				rows.Close()
				return err
			}
			allIDs = append(allIDs, id)
			allTexts = append(allTexts, text)
		}
		rows.Close()

		if len(allIDs) == 0 {
			fmt.Fprintf(os.Stderr, "Collection %q: no chunks to embed\n", coll)
			continue
		}

		vectorizedIDs, err := db.GetVectorizedChunkIDs(coll)
		if err != nil {
			return err
		}

		vectorized := make(map[int64]bool, len(vectorizedIDs))
		for _, id := range vectorizedIDs {
			vectorized[id] = true
		}

		var toEmbedIDs []int64
		var toEmbedTexts []string
		for i, id := range allIDs {
			if embedRebuild || !vectorized[id] {
				toEmbedIDs = append(toEmbedIDs, id)
				toEmbedTexts = append(toEmbedTexts, allTexts[i])
			}
		}

		if embedRebuild {
			if err := db.ClearCollectionVectors(coll); err != nil {
				return err
			}
		}

		if len(toEmbedIDs) == 0 {
			fmt.Fprintf(os.Stderr, "Collection %q: all %d chunks already embedded\n", coll, len(allIDs))
			continue
		}

		fmt.Fprintf(os.Stderr, "Collection %q: embedding %d/%d chunks\n", coll, len(toEmbedIDs), len(allIDs))

		bar := progressbar.NewOptions(-1,
			progressbar.OptionSetDescription("Embedding"),
			progressbar.OptionSetWriter(os.Stderr),
			progressbar.OptionShowCount(),
			progressbar.OptionThrottle(100*time.Millisecond),
		)

		progress := util.NewGuardedChan[ingest.SyncProgress](10)
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for update := range progress.Ch() {
				if update.TotalFiles > 0 {
					bar.ChangeMax(update.TotalFiles)
					bar.Set(update.FilesProcessed)
					if update.FilesProcessed == update.TotalFiles {
						bar.Finish()
						fmt.Fprintln(os.Stderr)
					}
				}
			}
		}()

		embedded, err := embedCollectionFn(ctx, proj, db, coll, toEmbedIDs, toEmbedTexts, embedConcurrency, embedRebuild, progress)
		progress.Close()
		wg.Wait()

		if err != nil {
			fmt.Fprintf(os.Stderr, "Collection %q: embedding interrupted after %d chunks: %v\n", coll, embedded, err)
			return err
		}

		fmt.Fprintf(os.Stderr, "Collection %q: embedded %d chunks\n", coll, embedded)
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}

	if embedNoPrune {
		return nil
	}

	orphans, err := db.GetOrphanedVectorChunks()
	if err != nil {
		return err
	}
	if len(orphans) == 0 {
		fmt.Fprintf(os.Stderr, "No orphaned vectors found\n")
		return nil
	}

	if pruneOrphansFn == nil {
		util.Logger.Warn().Msg("orphan vector removal unavailable (compile with -tags onnx)")
		return nil
	}

	fmt.Fprintf(os.Stderr, "Removing %d orphaned vectors\n", len(orphans))
	if err := pruneOrphansFn(proj, db, orphans); err != nil {
		return err
	}
	return nil
}

func killPreviousEmbed(pidPath string) {
	data, err := os.ReadFile(pidPath)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	// Signal 0 checks if process is alive (no signal sent).
	if err := proc.Signal(syscall.Signal(0)); err != nil {
		return
	}
	fmt.Fprintf(os.Stderr, "Killing previous embed process (PID %d)\n", pid)
	_ = proc.Signal(syscall.SIGTERM)
	time.Sleep(500 * time.Millisecond)
	// If still alive after SIGTERM, escalate.
	if err := proc.Signal(syscall.Signal(0)); err == nil {
		_ = proc.Signal(syscall.SIGKILL)
	}
}

var embedCmd = &cobra.Command{
	Use:   "embed",
	Short: "Compute and store vector embeddings",
	Long:  `Embed chunks for a collection that are missing vector embeddings, and optionally remove orphaned vectors.`,
	PreRun: func(cmd *cobra.Command, args []string) {
		if embedAll && embedCollection != "" {
			util.Logger.Error().Msg("--all and --collection flags are mutually exclusive")
			os.Exit(1)
		}
	},
	Run: func(cmd *cobra.Command, args []string) {
		if err := runEmbed(projectPath); err != nil {
			os.Exit(1)
		}
	},
}

func init() {
	embedCmd.Flags().BoolVar(&embedAll, "all", false, "Embed all configured collections")
	embedCmd.Flags().StringVarP(&embedCollection, "collection", "c", "", "Embed only the specified collection")
	embedCmd.Flags().IntVar(&embedConcurrency, "concurrency", 1, "Number of chunks to embed concurrently")
	embedCmd.Flags().BoolVar(&embedNoPrune, "no-prune", false, "Keep orphaned vectors after embedding")
	embedCmd.Flags().BoolVar(&embedRebuild, "rebuild", false, "Clear and re-embed all chunks")
	rootCmd.AddCommand(embedCmd)
}
