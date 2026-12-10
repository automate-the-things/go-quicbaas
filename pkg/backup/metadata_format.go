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

package backup

import (
	"bytes"
	"encoding/json"
)

// checkStoredMetadataFormat refuses stored metadata that is not in the current backup format: a field the format does not define (decoded strictly) or a shard that carries data. There is no compatibility path for the earlier format.
func checkStoredMetadataFormat(backupID string, raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var stored Backup
	if err := dec.Decode(&stored); err != nil {
		return &UnsupportedBackupFormatError{
			BackupID: backupID,
			Reason:   "metadata has a field the backup format does not define",
			Cause:    err,
		}
	}
	for _, shard := range stored.Shards {
		if shard != nil && len(shard.Data) > 0 {
			return &UnsupportedBackupFormatError{
				BackupID: backupID,
				Reason:   "metadata carries shard data",
			}
		}
	}
	return nil
}

// backupMetadataOnly returns the copy of a backup that is stored as metadata.json: every shard keeps its ID, index, term, checksum and size but not its Data, which is stored only in the data object (encrypted when the backup is). It never modifies b.
func backupMetadataOnly(b *Backup) *Backup {
	meta := *b
	if b.Shards != nil {
		meta.Shards = make(map[uint64]*ShardSnapshot, len(b.Shards))
		for id, shard := range b.Shards {
			if shard == nil {
				meta.Shards[id] = nil
				continue
			}
			copied := *shard
			copied.Data = nil
			meta.Shards[id] = &copied
		}
	}
	return &meta
}
