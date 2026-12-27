// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package orchestration

import (
	"context"
	"errors"

	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// ProjectWriterKind is the kind a project's writer-class refusal names.
const ProjectWriterKind = "project"

// projectPlatformKey marks a context whose project writes are status the
// platform sets, not class writes.
type projectPlatformKey struct{}

// ProjectPlatformWrite returns ctx marking its project updates as status
// the platform sets (the provisioner's state transitions): the store runs no
// writer-class check on them and keeps the record's writer. Only platform
// status paths set it; it is never read from a request. A create, a delete
// and a mark-deleting are class writes whatever ctx carries.
func ProjectPlatformWrite(ctx context.Context) context.Context {
	return context.WithValue(ctx, projectPlatformKey{}, true)
}

// projectPlatformWrite reports whether ProjectPlatformWrite marked ctx.
func projectPlatformWrite(ctx context.Context) bool {
	v, _ := ctx.Value(projectPlatformKey{}).(bool)
	return v
}

// checkProjectWriter runs the one-manager check of the class write op on the
// project name, whose stored record holds held (zero for a create), against
// the writer ctx carries (writerclass.WithWriter). A refusal, a writer with
// no class included, is the *writerclass.RefusedError naming the project and
// both records.
func checkProjectWriter(ctx context.Context, held writerclass.Record, op writerclass.Op, name string) error {
	writer, _ := writerclass.WriterFrom(ctx)
	err := writerclass.Check(held, writer, op)
	if err == nil {
		return nil
	}
	var refused *writerclass.RefusedError
	if errors.As(err, &refused) {
		refused.Kind, refused.Name = ProjectWriterKind, name
	}
	return err
}
