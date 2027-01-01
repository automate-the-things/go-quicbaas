// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

// Package main provides the QuicBaaS command-line interface.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/storage"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

var (
	// Migration flags.
	migrateSourceURL      string
	migrateDestURL        string
	migrateBatchSize      int
	migrateConcurrency    int
	migrateVerify         bool
	migrateDeleteSource   bool
	migrateRateLimit      int
	migrateCheckpoint     time.Duration
	migrateOutputFormat   string
	migrateFollowProgress bool
)

// Global migration manager.
var currentMigration *MigrationManager

// newMigrateCommands creates the migration command group.
func newMigrateCommands() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Data migration operations",
		Long: `Commands for managing data migration between storage systems.

These commands allow you to migrate data from one storage backend to another,
with support for verification, rate limiting, and progress tracking.`,
	}

	// Add subcommands
	cmd.AddCommand(newMigrateStartCommand())
	cmd.AddCommand(newMigrateStatusCommand())
	cmd.AddCommand(newMigrateCancelCommand())

	return cmd
}

// newMigrateStartCommand creates the migrate start command.
func newMigrateStartCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "start --source <url> --dest <url>",
		Short: "Start data migration",
		Long: `Copy one keyspace of the embedded go-qrdb node's store into another.

The node is the one store: the source and destination are key prefixes of
it, read and written through the CLI's client and its KV service. Keys keep
their path below the prefix.

The migration can be configured with various options including:
  - Batch size for processing keys in groups
  - Concurrency for parallel workers
  - Data verification after migration
  - Source data deletion after successful migration
  - Rate limiting to control bandwidth usage
  - Checkpoint intervals for progress tracking

Store URLs have the format:
  - node://<prefix>

Examples:
  # Copy every key under "users/" to "users-v2/"
  quicbaas migrate start --source node://users/ --dest node://users-v2/

  # Migration with verification and rate limiting
  quicbaas migrate start \
    --source node://users/ \
    --dest node://users-v2/ \
    --verify \
    --rate-limit 10240 \
    --batch-size 1000

  # Follow migration progress
  quicbaas migrate start \
    --source node://users/ \
    --dest node://users-v2/ \
    --follow`,
		RunE: runMigrateStart,
	}

	cmd.Flags().StringVar(&migrateSourceURL, "source", "", "Source storage URL (required)")
	cmd.Flags().StringVar(&migrateDestURL, "dest", "", "Destination storage URL (required)")
	cmd.Flags().IntVar(&migrateBatchSize, "batch-size", 1000, "Number of keys per batch")
	cmd.Flags().IntVar(&migrateConcurrency, "concurrency", 4, "Number of parallel workers")
	cmd.Flags().BoolVar(&migrateVerify, "verify", true, "Verify data after migration")
	cmd.Flags().BoolVar(&migrateDeleteSource, "delete-source", false, "Delete source data after successful migration")
	cmd.Flags().IntVar(&migrateRateLimit, "rate-limit", 0, "Rate limit in KB/s (0 = unlimited)")
	cmd.Flags().DurationVar(&migrateCheckpoint, "checkpoint", 30*time.Second, "Checkpoint interval")
	cmd.Flags().StringVar(&migrateOutputFormat, "output", "table", "Output format (json, table)")
	cmd.Flags().BoolVar(&migrateFollowProgress, "follow", false, "Follow migration progress until completion")

	cmd.MarkFlagRequired("source")
	cmd.MarkFlagRequired("dest")

	return cmd
}

// runMigrateStart executes the migrate start command.
func runMigrateStart(cmd *cobra.Command, args []string) error {
	ctx := context.Background()

	// Both sides are keyspaces of the embedded node's store.
	sourceStorage, destStorage, release, err := openNodeMigrationStores(ctx, migrateSourceURL, migrateDestURL)
	if err != nil {
		return api.NewOperationFailedError("open node store", err)
	}
	defer release()

	// Create migration configuration
	migrationConfig := &MigrationConfig{
		BatchSize:          migrateBatchSize,
		Concurrency:        migrateConcurrency,
		VerifyData:         migrateVerify,
		DeleteSource:       migrateDeleteSource,
		RateLimitKBps:      migrateRateLimit,
		CheckpointInterval: migrateCheckpoint,
	}

	// Create migration manager
	migrationMgr, err := NewMigrationManager(
		sourceStorage,
		destStorage,
		migrationConfig,
		asInterfaceLogger(log),
	)
	if err != nil {
		return api.NewOperationFailedError("create migration manager", err)
	}

	currentMigration = migrationMgr

	fmt.Println("Starting data migration...")
	fmt.Printf("  Source:      %s\n", migrateSourceURL)
	fmt.Printf("  Destination: %s\n", migrateDestURL)
	fmt.Printf("  Batch size:  %d\n", migrateBatchSize)
	fmt.Printf("  Concurrency: %d\n", migrateConcurrency)
	fmt.Printf("  Verify:      %v\n", migrateVerify)
	fmt.Println()

	// Start migration in a goroutine if following progress
	var resultChan chan *MigrationResult
	var errChan chan error

	if migrateFollowProgress {
		resultChan = make(chan *MigrationResult, 1)
		errChan = make(chan error, 1)

		go func() {
			result, err := migrationMgr.Migrate(ctx)
			if err != nil {
				errChan <- err
			} else {
				resultChan <- result
			}
		}()

		// Display progress updates
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case result := <-resultChan:
				ticker.Stop()
				return displayMigrationResult(result)

			case err := <-errChan:
				ticker.Stop()
				return api.NewOperationFailedError("migration", err)

			case <-ticker.C:
				progress := migrationMgr.GetProgress()
				displayMigrationProgress(progress)
			}
		}
	} else {
		// Run synchronously
		result, err := migrationMgr.Migrate(ctx)
		if err != nil {
			return api.NewOperationFailedError("migration", err)
		}

		return displayMigrationResult(result)
	}
}

// newMigrateStatusCommand creates the migrate status command.
func newMigrateStatusCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Check migration progress",
		Long: `Check the progress of an ongoing migration operation.

This command displays real-time statistics about the migration including:
  - Number of keys processed
  - Bytes transferred
  - Current rate (keys/second)
  - Elapsed time
  - Estimated remaining time

Examples:
  # Check migration status
  quicbaas migrate status

  # Check migration status with JSON output
  quicbaas migrate status --output json`,
		RunE: runMigrateStatus,
	}

	cmd.Flags().StringVar(&migrateOutputFormat, "output", "table", "Output format (json, table)")

	return cmd
}

// runMigrateStatus executes the migrate status command.
func runMigrateStatus(cmd *cobra.Command, args []string) error {
	if currentMigration == nil {
		return NewNoActiveMigrationError("migrate status")
	}

	progress := currentMigration.GetProgress()

	switch migrateOutputFormat {
	case "json":
		data, err := json.MarshalIndent(progress, "", "  ")
		if err != nil {
			return api.NewMarshalError(err)
		}
		fmt.Println(string(data))

	case "table":
		displayMigrationProgress(progress)

	default:
		return NewUnsupportedOutputFormatError("migrate status", migrateOutputFormat)
	}

	return nil
}

// newMigrateCancelCommand creates the migrate cancel command.
func newMigrateCancelCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cancel",
		Short: "Cancel ongoing migration",
		Long: `Cancel an ongoing migration operation and optionally rollback changes.

This command will stop the migration process. If rollback is enabled,
it will attempt to delete any data that was migrated to the destination.

Warning: Rollback is a best-effort operation and may not be able to
restore the system to its exact previous state.

Examples:
  # Cancel migration
  quicbaas migrate cancel

  # Cancel migration with rollback
  quicbaas migrate cancel --rollback`,
		RunE: runMigrateCancel,
	}

	var rollback bool
	cmd.Flags().BoolVar(&rollback, "rollback", false, "Rollback migrated data")

	return cmd
}

// runMigrateCancel executes the migrate cancel command.
func runMigrateCancel(cmd *cobra.Command, args []string) error {
	if currentMigration == nil {
		return NewNoActiveMigrationError("migrate cancel")
	}

	rollback, _ := cmd.Flags().GetBool("rollback")

	fmt.Println("Cancelling migration...")

	if rollback {
		fmt.Println("Rolling back migrated data...")
		ctx := context.Background()
		if err := currentMigration.Rollback(ctx); err != nil {
			return api.NewOperationFailedError("rollback", err)
		}
		fmt.Println("Rollback completed successfully")
	}

	currentMigration = nil
	fmt.Println("Migration cancelled")

	return nil
}

// Helper functions

// nodeMigrationStore is one key prefix of the embedded node's store, read
// and written through the CLI client's KV service. Keys it yields and takes
// are relative to the prefix, so a migration copies one keyspace of the node
// into another.
type nodeMigrationStore struct {
	ctx    context.Context
	kv     quicbaas.QRDBKVClient
	prefix string
}

// NewIterator scans the store's prefix and iterates it in key order, with
// the prefix stripped. Bounds apply to the stripped keys.
func (s *nodeMigrationStore) NewIterator(opts *storage.IteratorOptions) storage.Iterator {
	entries, err := s.kv.Scan(s.ctx, s.prefix)
	if err != nil {
		return &memoryIterator{err: err}
	}

	var lower, upper []byte
	if opts != nil {
		lower, upper = opts.LowerBound, opts.UpperBound
	}
	pairs := make([][2][]byte, 0, len(entries))
	for k, v := range entries {
		key := []byte(strings.TrimPrefix(k, s.prefix))
		if len(lower) > 0 && bytes.Compare(key, lower) < 0 {
			continue
		}
		if len(upper) > 0 && bytes.Compare(key, upper) >= 0 {
			continue
		}
		pairs = append(pairs, [2][]byte{key, v})
	}
	sort.Slice(pairs, func(i, j int) bool {
		return bytes.Compare(pairs[i][0], pairs[j][0]) < 0
	})
	return &memoryIterator{pairs: pairs, pos: -1}
}

// Set writes key, under the store's prefix, to the node.
func (s *nodeMigrationStore) Set(key, value []byte) error {
	return s.kv.Put(s.ctx, s.prefix+string(key), value)
}

// parseNodeStoreURL returns the key prefix a node://<prefix> URL names. The
// embedded node is the one store, so node is the only scheme.
func parseNodeStoreURL(url string) (string, error) {
	parts := strings.SplitN(url, "://", 2)
	if len(parts) != 2 {
		return "", NewInvalidStorageURLError("parseNodeStoreURL", url)
	}
	if parts[0] != "node" {
		return "", NewUnsupportedStorageSchemeError("parseNodeStoreURL", parts[0])
	}
	return parts[1], nil
}

// openNodeMigrationStores opens the source and destination keyspaces of the
// embedded node's store. The release func closes the CLI client.
func openNodeMigrationStores(ctx context.Context, sourceURL, destURL string) (*nodeMigrationStore, *nodeMigrationStore, func(), error) {
	srcPrefix, err := parseNodeStoreURL(sourceURL)
	if err != nil {
		return nil, nil, nil, err
	}
	dstPrefix, err := parseNodeStoreURL(destURL)
	if err != nil {
		return nil, nil, nil, err
	}
	if srcPrefix == dstPrefix {
		return nil, nil, nil, errors.Newf(errors.ErrInvalidInput, "migrate", "source and destination are the same keyspace %q", srcPrefix)
	}

	client, err := sdkClientFactory()
	if err != nil {
		return nil, nil, nil, err
	}
	release := func() { _ = closeSDKClient() }

	data, err := client.QRDBData()
	if err != nil {
		release()
		return nil, nil, nil, err
	}
	if data == nil {
		release()
		return nil, nil, nil, errors.Newf(errors.ErrConfiguration, "migrate", "node data service unavailable")
	}

	kv := data.KV()
	return &nodeMigrationStore{ctx: ctx, kv: kv, prefix: srcPrefix},
		&nodeMigrationStore{ctx: ctx, kv: kv, prefix: dstPrefix},
		release, nil
}

// displayMigrationProgress displays migration progress.
func displayMigrationProgress(progress *MigrationProgress) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	defer w.Flush()

	fmt.Fprintln(w, "\n=== Migration Progress ===")
	fmt.Fprintf(w, "Keys Processed:\t%d\n", progress.KeysProcessed)
	fmt.Fprintf(w, "Bytes Processed:\t%s\n", formatBytes(progress.BytesProcessed))
	fmt.Fprintf(w, "Elapsed Time:\t%s\n", progress.ElapsedTime.Round(time.Second))
	fmt.Fprintf(w, "Current Rate:\t%.2f keys/sec\n", progress.CurrentRate)

	if progress.EstimatedTotal > 0 {
		fmt.Fprintf(w, "Progress:\t%.2f%%\n", progress.PercentComplete)
		fmt.Fprintf(w, "Estimated Remaining:\t%s\n", progress.EstimatedRemaining.Round(time.Second))
	}

	fmt.Fprintln(w)
}

// displayMigrationResult displays migration result.
func displayMigrationResult(result *MigrationResult) error {
	switch migrateOutputFormat {
	case "json":
		data, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return api.NewMarshalError(err)
		}
		fmt.Println(string(data))

	case "table":
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
		defer w.Flush()

		fmt.Fprintln(w, "\n=== Migration Complete ===")
		fmt.Fprintf(w, "Keys Processed:\t%d\n", result.KeysProcessed)
		fmt.Fprintf(w, "Keys Failed:\t%d\n", result.KeysFailed)
		fmt.Fprintf(w, "Bytes Transferred:\t%s\n", formatBytes(result.BytesTransferred))
		fmt.Fprintf(w, "Duration:\t%s\n", result.Duration.Round(time.Second))
		fmt.Fprintf(w, "Start Time:\t%s\n", result.StartTime.Format(time.RFC3339))
		fmt.Fprintf(w, "End Time:\t%s\n", result.EndTime.Format(time.RFC3339))

		if len(result.Errors) > 0 {
			fmt.Fprintf(w, "\nErrors:\t%d\n", len(result.Errors))
			for i, err := range result.Errors {
				if i < 10 { // Show first 10 errors
					fmt.Fprintf(w, "  %d.\t%v\n", i+1, err)
				}
			}
			if len(result.Errors) > 10 {
				fmt.Fprintf(w, "  ...\t(%d more errors)\n", len(result.Errors)-10)
			}
		}

		fmt.Fprintln(w)

		if result.KeysFailed > 0 {
			return NewMigrationPartialFailureError("displayMigrationResult", result.KeysFailed)
		}

	default:
		return NewUnsupportedOutputFormatError("displayMigrationResult", migrateOutputFormat)
	}

	return nil
}
