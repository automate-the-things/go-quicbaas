// backupOps holds the Backup view's create and restore exclusion. The state
// lives at module level, not in the component: a create or restore request
// keeps running after the user navigates away, and a newly mounted Backup
// view must not offer Create or another Restore until it finishes. Callers
// end an operation in `finally`, never on unmount.

let creating = $state(false);
let restoringId: string | null = $state(null);

export const backupOps = {
  /** creating is true while a create request runs. */
  get creating(): boolean {
    return creating;
  },
  /** restoringId is the backup a restore is running on, or null. */
  get restoringId(): string | null {
    return restoringId;
  },
  /** busy is true while a create or a restore runs. */
  get busy(): boolean {
    return creating || restoringId !== null;
  },
};

/** beginCreate marks a create as running; false when another operation runs. */
export function beginCreate(): boolean {
  if (creating || restoringId !== null) return false;
  creating = true;
  return true;
}

export function endCreate(): void {
  creating = false;
}

/** beginRestore marks a restore of id as running; false when another operation runs. */
export function beginRestore(id: string): boolean {
  if (creating || restoringId !== null) return false;
  restoringId = id;
  return true;
}

export function endRestore(): void {
  restoringId = null;
}

/** resetBackupOps clears both flags. Tests only. */
export function resetBackupOps(): void {
  creating = false;
  restoringId = null;
}
