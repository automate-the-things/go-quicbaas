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

/**
 * Backup operation state store.
 *
 * Holds whether a backup create or restore is running. It lives at module
 * level, so it outlives BackupView: a create or restore that is still
 * running after the user navigates away and back keeps the other one off
 * until its request finishes.
 */

export interface BackupOpsState {
  /** creating is true while a create request runs. */
  creating: boolean;
  /** restoringId is the backup a restore is running on, or null. */
  restoringId: string | null;
  /**
   * listVersion counts finished creates. A create that outlives the view
   * that started it bumps it, so the BackupView that is mounted lists again.
   */
  listVersion: number;
}

export const backupOps: BackupOpsState = $state({ creating: false, restoringId: null, listVersion: 0 });

/** resetBackupOps sets every field back; tests call it between cases. */
export function resetBackupOps(): void {
  backupOps.creating = false;
  backupOps.restoringId = null;
  backupOps.listVersion = 0;
}
