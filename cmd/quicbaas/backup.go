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
	"context"
	"fmt"
	"math"
	"os"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/jeremyhahn/go-quicbaas/pkg/backup"
	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
)

var (
	// Backup create flags.
	backupCompression string
	backupEncryption  string
	backupIncremental bool
	backupStoragePath string
	backupEncryptKey  string

	// Backup list flags.
	backupListLimit int

	// Backup restore flags.
	backupRestorePointInTime  string
	backupRestoreVerify       bool
	backupRestoreSkipExisting bool

	// Backup delete flags.
	backupDeleteForce bool

	// Backup output format.
	backupOutputFormat string

	// Multi-backend storage flags.
	backupStorageType      string
	backupStorageBucket    string
	backupStorageRegion    string
	backupStorageEndpoint  string
	backupStorageContainer string
	backupCredentialsFile  string
	backupStorageProfile   string
)

// newBackupCommands creates the backup command group.
func newBackupCommands() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "backup",
		Short: "Backup and restore operations",
		Long: `Backup and restore operations for QuicBaaS.

These commands allow you to create, list, restore, delete, verify, and monitor backups.
Backups are full or incremental. The node's own backup settings decide the
compression, the encryption and the storage of its backups: every backup
command refuses the storage flags.`,
	}

	// Add persistent flags for all backup commands
	cmd.PersistentFlags().StringVar(&backupOutputFormat, "output", "table", "Output format (json, yaml, table, raw)")

	// Multi-backend storage flags
	cmd.PersistentFlags().StringVar(&backupStorageType, "storage-type", "local", backupStorageFlagUsage)
	cmd.PersistentFlags().StringVar(&backupStorageBucket, "bucket", "", backupStorageFlagUsage)
	cmd.PersistentFlags().StringVar(&backupStorageRegion, "region", "", backupStorageFlagUsage)
	cmd.PersistentFlags().StringVar(&backupStorageEndpoint, "endpoint", "", backupStorageFlagUsage)
	cmd.PersistentFlags().StringVar(&backupStorageContainer, "container", "", backupStorageFlagUsage)
	cmd.PersistentFlags().StringVar(&backupCredentialsFile, "credentials-file", "", backupStorageFlagUsage)
	cmd.PersistentFlags().StringVar(&backupStorageProfile, "profile", "", backupStorageFlagUsage)

	// Add subcommands
	cmd.AddCommand(newBackupCreateCommand())
	cmd.AddCommand(newBackupListCommand())
	cmd.AddCommand(newBackupRestoreCommand())
	cmd.AddCommand(newBackupDeleteCommand())
	cmd.AddCommand(newBackupVerifyCommand())
	cmd.AddCommand(newBackupStatusCommand())

	return cmd
}

// newBackupCreateCommand creates the backup create command.
func newBackupCreateCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a new backup",
		Long: `Create a new backup of the QuicBaaS database.

This command creates a backup of all data in the database, with the
compression and encryption as the node is configured. The backup can be either
a full backup (default) or an incremental backup based on the last full backup.

The node chooses the compression, the encryption and the storage from its own
backup settings, and no request can change them: --compression, --encryption,
--encrypt-key and the storage flags are refused, and no backup is made. The
node identifies the backup by the backup ID it prints, not by the name.

Examples:
  # Create a full backup
  quicbaas backup create my-backup

  # Create an incremental backup
  quicbaas backup create my-backup --incremental`,
		Args: cobra.ExactArgs(1),
		RunE: runBackupCreateCommand,
	}

	cmd.Flags().StringVar(&backupCompression, "compression", "", "Not supported: the node uses its own backup compression")
	cmd.Flags().StringVar(&backupEncryption, "encryption", "", "Not supported: the node uses its own backup encryption")
	cmd.Flags().BoolVar(&backupIncremental, "incremental", false, "Create incremental backup")
	cmd.Flags().StringVar(&backupStoragePath, "storage-path", "", "Not supported: the node stores backups in its own configured backup storage")
	cmd.Flags().StringVar(&backupEncryptKey, "encrypt-key", "", "Not supported: the node encrypts with its own backup.encryption_key")

	return cmd
}

// runBackupCreateCommand executes the backup create command.
func runBackupCreateCommand(cmd *cobra.Command, args []string) error {
	backupName := args[0]

	// The node encrypts with its own backup.encryption_key; no request
	// carries a key, so one given here would be dropped without a word.
	if backupEncryptKey != "" {
		return &BackupCLIError{
			Op:      "create",
			Message: "--encrypt-key is not supported: the node encrypts with its own backup.encryption_key, and the key was not sent",
		}
	}

	if backupCompression != "" {
		if _, err := parseCompressionType(backupCompression); err != nil {
			return err
		}
	}
	if backupEncryption != "" {
		if _, err := parseEncryptionType(backupEncryption); err != nil {
			return err
		}
	}

	// The node's create reads neither setting on any transport: a value
	// given here would leave, for example, an unencrypted backup reported
	// as a success.
	if backupCompression != "" {
		return &BackupCLIError{Op: "create", Message: createCompressionRefusal}
	}
	if backupEncryption != "" {
		return &BackupCLIError{Op: "create", Message: createEncryptionRefusal}
	}
	if err := refuseBackupStorageFlags(cmd, "create"); err != nil {
		return err
	}

	// Determine backup type
	backupType := "full"
	if backupIncremental {
		backupType = "incremental"
	}

	// Create context with timeout
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	// Create client using factory
	client, err := backupClientFactory()
	if err != nil {
		return &BackupCLIError{
			Op:      "create",
			Message: "failed to create backup client",
			Cause:   err,
		}
	}
	defer client.Close()

	// Build request
	req := &BackupCreateRequest{
		Name:       backupName,
		BackupType: backupType,
		Tags: map[string]string{
			"name": backupName,
		},
	}

	fmt.Fprintf(os.Stdout, "Creating backup '%s'...\n", backupName)
	fmt.Fprintf(os.Stdout, "  Type: %s\n", backupType)

	// Execute backup via REST API
	resp, err := client.CreateBackup(ctx, req)
	if err != nil {
		return &BackupCLIError{
			Op:      "create",
			Message: "backup creation failed",
			Cause:   err,
		}
	}

	if resp == nil {
		return &BackupCLIError{Op: "create", Message: "the node returned no answer"}
	}

	// Show what the node reported. The type is the requested one when the
	// answer has none; compression and encryption are never filled in from
	// the request.
	if resp.Type == "" {
		resp.Type = backupType
	}
	if resp.Compression == "" {
		resp.Compression = backupNotReported
	}
	if resp.Encryption == "" {
		resp.Encryption = backupNotReported
	}

	// Format output
	formatter := cli.NewFormatter(true)
	format, err := cli.ParseOutputFormat(backupOutputFormat)
	if err != nil {
		return err
	}

	return formatter.FormatBackupCreateResponse(resp, format, os.Stdout)
}

// newBackupListCommand creates the backup list command.
func newBackupListCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List all backups",
		Long: `List all available backups with their metadata.

This command displays the backups in the node's own configured backup
storage, including their size, type, compression, encryption, and creation
timestamp. The storage flags are refused.

Examples:
  # List all backups as a table (default)
  quicbaas backup list

  # List backups as JSON
  quicbaas backup list --output json

  # List first 10 backups
  quicbaas backup list --limit 10`,
		Args: cobra.NoArgs,
		RunE: runBackupListCommand,
	}

	cmd.Flags().IntVar(&backupListLimit, "limit", 100, "Maximum number of backups to list")
	cmd.Flags().StringVar(&backupStoragePath, "storage-path", "", backupStorageFlagUsage)

	return cmd
}

// runBackupListCommand executes the backup list command.
func runBackupListCommand(cmd *cobra.Command, args []string) error {
	if err := refuseBackupStorageFlags(cmd, "list"); err != nil {
		return err
	}

	// Create context with timeout
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	// Create client using factory
	client, err := backupClientFactory()
	if err != nil {
		return &BackupCLIError{
			Op:      "list",
			Message: "failed to create backup client",
			Cause:   err,
		}
	}
	defer client.Close()

	// Build request
	req := &BackupListRequest{
		Limit: backupListLimit,
	}

	// Execute list via REST API
	resp, err := client.ListBackups(ctx, req)
	if err != nil {
		return &BackupCLIError{
			Op:      "list",
			Message: "failed to list backups",
			Cause:   err,
		}
	}
	if resp == nil {
		return &BackupCLIError{Op: "list", Message: "the node returned no answer"}
	}
	if resp.StoragePath == "" {
		resp.StoragePath = backupNotReported
	}

	// Format output
	formatter := cli.NewFormatter(true)
	format, err := cli.ParseOutputFormat(backupOutputFormat)
	if err != nil {
		return err
	}

	return formatter.FormatBackupListResponse(resp, format, os.Stdout)
}

// newBackupRestoreCommand creates the backup restore command.
func newBackupRestoreCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "restore <backup-id>",
		Short: "Restore from a backup",
		Long: `Restore data from a backup.

This command restores data from a previously created backup, and can verify
backup integrity before restoring. The node restores the whole backup from
its own configured backup storage, decrypts it with its own
backup.encryption_key and overwrites existing keys: --skip-existing,
--point-in-time, --encrypt-key and the storage flags are refused, and nothing
is restored.

WARNING: This operation will overwrite existing data in the database!
Use with caution and ensure you have recent backups before restoring.

Examples:
  # Restore from a backup
  quicbaas backup restore backup-prod-1729123456

  # Restore with checksum verification
  quicbaas backup restore backup-prod-1729123456 --verify
`,
		Args: cobra.ExactArgs(1),
		RunE: runBackupRestoreCommand,
	}

	cmd.Flags().StringVar(&backupRestorePointInTime, "point-in-time", "", "Not supported: the node restores the whole backup; nothing is restored")
	cmd.Flags().BoolVar(&backupRestoreVerify, "verify", true, "Verify backup integrity before restoring")
	cmd.Flags().BoolVar(&backupRestoreSkipExisting, "skip-existing", false, "Not supported: the node overwrites existing keys and cannot skip them; nothing is restored")
	cmd.Flags().StringVar(&backupStoragePath, "storage-path", "", "Not supported: the node restores from its own configured backup storage; nothing is restored")
	cmd.Flags().StringVar(&backupEncryptKey, "encrypt-key", "", "Not supported: the node decrypts with its own backup.encryption_key; nothing is restored")

	return cmd
}

// runBackupRestoreCommand executes the backup restore command.
func runBackupRestoreCommand(cmd *cobra.Command, args []string) error {
	backupID := args[0]

	// Parse point-in-time if provided
	var pitTimestamp time.Time
	if backupRestorePointInTime != "" {
		var err error
		pitTimestamp, err = time.Parse(time.RFC3339, backupRestorePointInTime)
		if err != nil {
			return &BackupCLIError{
				Op:      "restore",
				Message: fmt.Sprintf("invalid point-in-time timestamp: %v (use RFC3339 format: 2025-10-14T12:00:00Z)", err),
			}
		}
	}

	// The node's restore overwrites existing keys and restores the whole
	// backup on every transport: an option it does not carry out is refused
	// before any client is built, so nothing is restored.
	if backupRestoreSkipExisting {
		return &BackupCLIError{Op: "restore", Message: restoreSkipExistingRefusal}
	}
	if !pitTimestamp.IsZero() {
		return &BackupCLIError{Op: "restore", Message: restorePointInTimeRefusal}
	}
	if backupEncryptKey != "" {
		return &BackupCLIError{Op: "restore", Message: restoreEncryptKeyRefusal}
	}
	if err := refuseBackupStorageFlags(cmd, "restore"); err != nil {
		return err
	}

	// Create context with timeout
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	// Create client using factory
	client, err := backupClientFactory()
	if err != nil {
		return &BackupCLIError{
			Op:      "restore",
			Message: "failed to create backup client",
			Cause:   err,
		}
	}
	defer client.Close()

	// Build request
	req := &BackupRestoreRequest{
		BackupID:       backupID,
		VerifyChecksum: backupRestoreVerify,
	}

	fmt.Fprintf(os.Stdout, "Restoring from backup '%s'...\n", backupID)
	fmt.Fprintf(os.Stdout, "  Verify checksums: %v\n", backupRestoreVerify)

	// Execute restore via REST API
	resp, err := client.RestoreBackup(ctx, req)
	if err != nil {
		return &BackupCLIError{
			Op:      "restore",
			Message: "restore failed",
			Cause:   err,
		}
	}

	// Format output
	formatter := cli.NewFormatter(true)
	format, err := cli.ParseOutputFormat(backupOutputFormat)
	if err != nil {
		return err
	}

	return formatter.FormatBackupRestoreResponse(resp, format, os.Stdout)
}

// newBackupDeleteCommand creates the backup delete command.
func newBackupDeleteCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "delete <backup-id>",
		Short: "Delete a backup",
		Long: `Delete a backup from storage.

This command permanently deletes a backup from the node's own configured
backup storage. Use with caution as this operation cannot be undone. The
storage flags are refused, and nothing is deleted.

Examples:
  # Delete a backup (with confirmation)
  quicbaas backup delete backup-prod-1729123456

  # Delete without confirmation
  quicbaas backup delete backup-prod-1729123456 --yes`,
		Args: cobra.ExactArgs(1),
		RunE: runBackupDeleteCommand,
	}

	cmd.Flags().BoolVarP(&backupDeleteForce, "yes", "y", false, "Skip confirmation prompt")
	cmd.Flags().StringVar(&backupStoragePath, "storage-path", "", backupStorageFlagUsage)

	return cmd
}

// runBackupDeleteCommand executes the backup delete command.
func runBackupDeleteCommand(cmd *cobra.Command, args []string) error {
	backupID := args[0]

	// Refuse an ID that is not a single safe name before any transport sees it.
	if err := backup.ValidateBackupID(backupID); err != nil {
		return &BackupCLIError{
			Op:      "delete",
			Message: "invalid backup ID",
			Cause:   err,
		}
	}

	// The node would delete the backup with this ID from its own storage,
	// not from the storage named here.
	if err := refuseBackupStorageFlags(cmd, "delete"); err != nil {
		return err
	}

	// Confirmation prompt unless --yes is specified
	if !backupDeleteForce {
		fmt.Printf("Are you sure you want to delete backup '%s'? This operation cannot be undone. (y/N): ", backupID)
		var response string
		if _, err := fmt.Scanln(&response); err != nil {
			// Treat empty input as "no"
			fmt.Println("Delete cancelled")
			return nil
		}
		if response != "y" && response != "yes" && response != "Y" && response != "YES" {
			fmt.Println("Delete cancelled")
			return nil
		}
	}

	// Create client using factory
	client, err := backupClientFactory()
	if err != nil {
		return &BackupCLIError{
			Op:      "delete",
			Message: "failed to create backup client",
			Cause:   err,
		}
	}
	defer client.Close()

	// Create context with timeout
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	// Build request
	req := &BackupDeleteRequest{
		BackupID: backupID,
	}

	fmt.Fprintf(os.Stdout, "Deleting backup '%s'...\n", backupID)

	// Execute delete via REST API
	resp, err := client.DeleteBackup(ctx, req)
	if err != nil {
		return &BackupCLIError{
			Op:      "delete",
			Message: "delete failed",
			Cause:   err,
		}
	}

	// Format output
	formatter := cli.NewFormatter(true)
	format, err := cli.ParseOutputFormat(backupOutputFormat)
	if err != nil {
		return err
	}

	if err := formatter.FormatBackupDeleteResponse(resp, format, os.Stdout); err != nil {
		return err
	}
	if !resp.Deleted {
		return &BackupCLIError{Op: "delete", Message: fmt.Sprintf("the node did not delete backup '%s'", backupID)}
	}
	return nil
}

// newBackupVerifyCommand creates the backup verify command.
func newBackupVerifyCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "verify <backup-id>",
		Short: "Verify backup integrity",
		Long: `Verify the integrity of a backup.

This command verifies that a backup is valid and can be restored by checking:
  - Backup metadata is valid
  - All shard snapshots are present
  - Checksums match for all data
  - Compression and encryption can be read
  - Data structure is valid

The node reads the backup from its own configured backup storage, with its own
backup.encryption_key: --encrypt-key and the storage flags are refused.

Examples:
  # Verify a backup
  quicbaas backup verify backup-prod-1729123456

  # Verify backup as JSON output
  quicbaas backup verify backup-prod-1729123456 --output json`,
		Args: cobra.ExactArgs(1),
		RunE: runBackupVerifyCommand,
	}

	cmd.Flags().StringVar(&backupStoragePath, "storage-path", "", backupStorageFlagUsage)
	cmd.Flags().StringVar(&backupEncryptKey, "encrypt-key", "", "Not supported: the node reads the backup with its own backup.encryption_key")

	return cmd
}

// runBackupVerifyCommand executes the backup verify command.
func runBackupVerifyCommand(cmd *cobra.Command, args []string) error {
	backupID := args[0]

	if backupEncryptKey != "" {
		return &BackupCLIError{Op: "verify", Message: verifyEncryptKeyRefusal}
	}
	if err := refuseBackupStorageFlags(cmd, "verify"); err != nil {
		return err
	}

	// Create client using factory
	client, err := backupClientFactory()
	if err != nil {
		return &BackupCLIError{
			Op:      "verify",
			Message: "failed to create backup client",
			Cause:   err,
		}
	}
	defer client.Close()

	// Create context with timeout
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	// Build request
	req := &BackupVerifyRequest{
		BackupID: backupID,
	}

	fmt.Fprintf(os.Stdout, "Verifying backup '%s'...\n", backupID)

	// Execute verify via REST API
	resp, err := client.VerifyBackup(ctx, req)
	if err != nil {
		return &BackupCLIError{
			Op:      "verify",
			Message: "verification failed",
			Cause:   err,
		}
	}

	// Format output
	formatter := cli.NewFormatter(true)
	format, err := cli.ParseOutputFormat(backupOutputFormat)
	if err != nil {
		return err
	}

	return formatter.FormatBackupVerifyResponse(resp, format, os.Stdout)
}

// newBackupStatusCommand creates the backup status command.
func newBackupStatusCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status [backup-id]",
		Short: "Show backup status and progress",
		Long: `Show the status of backup operations.

Without a backup ID, shows the status of any currently running backup operation.
With a backup ID, shows detailed status information for that specific backup.

This command displays:
  - Current backup operation status (if running)
  - Progress percentage and ETA
  - Shards processed
  - Bytes processed
  - Any errors encountered

The node reports on its own configured backup storage: the storage flags are
refused.

Examples:
  # Show status of current backup operation
  quicbaas backup status

  # Show status of specific backup
  quicbaas backup status backup-prod-1729123456

  # Show status as JSON
  quicbaas backup status --output json`,
		Args: cobra.MaximumNArgs(1),
		RunE: runBackupStatusCommand,
	}

	cmd.Flags().StringVar(&backupStoragePath, "storage-path", "", backupStorageFlagUsage)

	return cmd
}

// runBackupStatusCommand executes the backup status command.
func runBackupStatusCommand(cmd *cobra.Command, args []string) error {
	if err := refuseBackupStorageFlags(cmd, "status"); err != nil {
		return err
	}

	// Create client using factory
	client, err := backupClientFactory()
	if err != nil {
		return &BackupCLIError{
			Op:      "status",
			Message: "failed to create backup client",
			Cause:   err,
		}
	}
	defer client.Close()

	// Create context with timeout
	ctx, cancel := context.WithTimeout(context.Background(), globalTimeout)
	defer cancel()

	var backupID string
	if len(args) > 0 {
		backupID = args[0]
	}

	// If a backup ID is provided, show status for that backup
	if backupID != "" {
		return showBackupDetails(ctx, client, backupID)
	}

	// Otherwise, show status of active backup operations
	return showActiveBackupStatus(ctx, client)
}

// showBackupDetails shows detailed status for a specific backup.
func showBackupDetails(ctx context.Context, client BackupClient, backupID string) error {
	// First verify the backup exists by getting its verification status
	req := &BackupVerifyRequest{
		BackupID: backupID,
	}

	resp, err := client.VerifyBackup(ctx, req)
	if err != nil {
		return &BackupCLIError{
			Op:      "status",
			Message: fmt.Sprintf("failed to get status for backup '%s'", backupID),
			Cause:   err,
		}
	}

	// Format output
	formatter := cli.NewFormatter(true)
	format, err := cli.ParseOutputFormat(backupOutputFormat)
	if err != nil {
		return err
	}

	// Create status response with verification info
	statusResp := &cli.BackupStatusResponse{
		BackupID:       backupID,
		State:          "completed",
		Progress:       100,
		ShardsTotal:    resp.ShardsValid,
		ShardsComplete: resp.ShardsValid,
		Valid:          resp.Valid,
		ChecksumValid:  resp.ChecksumValid,
		Issues:         resp.Issues,
		Timestamp:      resp.Timestamp,
	}

	return formatter.FormatBackupStatusResponse(statusResp, format, os.Stdout)
}

// backupStatusPageSize is the number of backups the status asks for first.
const backupStatusPageSize = 100

// listBackupsForStatus lists every backup. The list is in the order of the
// backup IDs, so the newest backup can be on any page. Not every transport
// carries an offset, so a list that fills its limit is asked for again with a
// larger one.
func listBackupsForStatus(ctx context.Context, client BackupClient) (*cli.BackupListResponse, error) {
	limit := backupStatusPageSize
	for {
		resp, err := client.ListBackups(ctx, &BackupListRequest{Limit: limit})
		if err != nil {
			return nil, err
		}
		if max(len(resp.Backups), resp.TotalCount) < limit || limit > math.MaxInt32/10 {
			return resp, nil
		}
		limit *= 10
	}
}

// showActiveBackupStatus shows the status of the newest backup.
func showActiveBackupStatus(ctx context.Context, client BackupClient) error {
	resp, err := listBackupsForStatus(ctx, client)
	if err != nil {
		return &BackupCLIError{
			Op:      "status",
			Message: "failed to get backup status",
			Cause:   err,
		}
	}

	// Format output
	formatter := cli.NewFormatter(true)
	format, err := cli.ParseOutputFormat(backupOutputFormat)
	if err != nil {
		return err
	}

	// If no backups found, show empty status
	if len(resp.Backups) == 0 {
		statusResp := &cli.BackupStatusResponse{
			State:     "idle",
			Message:   "No backup operations in progress. No backups found.",
			Timestamp: time.Now(),
		}
		return formatter.FormatBackupStatusResponse(statusResp, format, os.Stdout)
	}

	// Show most recent backup status
	mostRecent := slices.MaxFunc(resp.Backups, func(a, b cli.BackupInfo) int {
		return a.Timestamp.Compare(b.Timestamp)
	})
	message := fmt.Sprintf("Last backup: %s (%s)", mostRecent.ID, mostRecent.Type)
	if listed := len(resp.Backups); resp.TotalCount > listed {
		message += fmt.Sprintf(", the newest of the %d backups listed, out of %d", listed, resp.TotalCount)
	}
	statusResp := &cli.BackupStatusResponse{
		BackupID:       mostRecent.ID,
		State:          "completed",
		Progress:       100,
		ShardsTotal:    mostRecent.NumShards,
		ShardsComplete: mostRecent.NumShards,
		BytesTotal:     mostRecent.Size,
		BytesComplete:  mostRecent.Size,
		Message:        message,
		Timestamp:      mostRecent.Timestamp,
	}

	return formatter.FormatBackupStatusResponse(statusResp, format, os.Stdout)
}

// Helper functions

func parseCompressionType(s string) (backup.CompressionType, error) {
	switch s {
	case "none":
		return backup.CompressionNone, nil
	case "gzip":
		return backup.CompressionGzip, nil
	case "zstd":
		return backup.CompressionZstd, nil
	default:
		return "", &BackupCLIError{
			Op:      "parse",
			Message: fmt.Sprintf("unsupported compression type: %s (valid: none, gzip, zstd)", s),
		}
	}
}

func parseEncryptionType(s string) (backup.EncryptionType, error) {
	switch s {
	case "none":
		return backup.EncryptionNone, nil
	case "aes256":
		return backup.EncryptionAES256GCM, nil
	default:
		return "", &BackupCLIError{
			Op:      "parse",
			Message: fmt.Sprintf("unsupported encryption type: %s (valid: none, aes256)", s),
		}
	}
}

// backupNotReported is shown for a backup setting the node's answer does
// not carry.
const backupNotReported = "not reported by the node"

// backupStorageFlagUsage is the help of a storage flag.
const backupStorageFlagUsage = "Not supported: the node uses its own configured backup storage"

// Refusals of the options a backup command does not carry out: the node's
// backup service reads none of them on any transport.
const (
	createCompressionRefusal = "--compression is not supported: the node compresses with its own backup compression setting; no backup was made"
	createEncryptionRefusal  = "--encryption is not supported: the node's own backup settings decide whether a backup is encrypted; no backup was made"
	restoreEncryptKeyRefusal = "--encrypt-key is not supported: the node decrypts with its own backup.encryption_key, and the key was not sent; nothing was restored"
	verifyEncryptKeyRefusal  = "--encrypt-key is not supported: the node reads the backup with its own backup.encryption_key, and the key was not sent; nothing was verified"
	backupStorageRefusal     = "the node uses its own configured backup storage; nothing was sent to the node"
)

// refuseBackupStorageFlags fails when a storage flag is given: no request
// carries a storage setting, so the node would use its own store.
func refuseBackupStorageFlags(cmd *cobra.Command, op string) error {
	given := []struct {
		flag string
		set  bool
	}{
		{"storage-path", backupStoragePath != ""},
		{"storage-type", cmd.Flags().Changed("storage-type") || (backupStorageType != "" && backupStorageType != "local")},
		{"bucket", backupStorageBucket != ""},
		{"region", backupStorageRegion != ""},
		{"endpoint", backupStorageEndpoint != ""},
		{"container", backupStorageContainer != ""},
		{"credentials-file", backupCredentialsFile != ""},
		{"profile", backupStorageProfile != ""},
	}
	for _, g := range given {
		if g.set {
			return &BackupCLIError{Op: op, Message: fmt.Sprintf("--%s is not supported: %s", g.flag, backupStorageRefusal)}
		}
	}
	return nil
}

// BackupCLIError is an error type for backup CLI operations.
type BackupCLIError struct {
	Op      string
	Message string
	Cause   error
}

// Error implements the error interface.
func (e *BackupCLIError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("backup %s: %s: %v", e.Op, e.Message, e.Cause)
	}
	return fmt.Sprintf("backup %s: %s", e.Op, e.Message)
}

// Unwrap returns the underlying error.
func (e *BackupCLIError) Unwrap() error {
	return e.Cause
}
