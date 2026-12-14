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

package sdlc

import (
	"context"
	"errors"
	"strings"
)

// ArmedMerge records one ArmMerge: the pull request and the head it was
// armed on.
type ArmedMerge struct {
	Number int
	Head   string
}

// ReconcileMergeArming is the poll side of the disarm (plan #2364 S3): it
// needs no webhook, so a lost or late delivery, or a project with no
// webhook at all, still has every armed pull request whose head moved
// disarmed on the next poll. For each record it reads the pull request:
//
//   - a head other than the armed one is disarmed, and the record dropped;
//   - a merged, closed or vanished pull request has nothing armed to undo,
//     and the record is dropped;
//   - the armed head, still open, stays armed and its record is kept.
//
// A forge that cannot arm (ErrForgeUnsupported) or no longer has the pull
// request (ErrNotFound) counts as disarmed. A record whose read or disarm
// fails is kept, so the next poll tries it again, and its error is joined
// into the result; the other records are still reconciled. still holds the
// records that remain armed or unsettled, in input order, and disarmed the
// numbers disarmed by this pass.
func ReconcileMergeArming(ctx context.Context, forge ForgeBackend, binding *ProjectBinding, armed []ArmedMerge) (still []ArmedMerge, disarmed []int, err error) {
	if forge == nil {
		return nil, nil, &InvalidInputError{Field: "forge", Message: "reconciling merge arming needs a forge"}
	}
	if binding == nil {
		return nil, nil, &InvalidInputError{Field: "binding", Message: "reconciling merge arming needs a project binding"}
	}
	repo := binding.Repo()
	var errs []error
	for i, record := range armed {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return append(still, armed[i:]...), disarmed, errors.Join(append(errs, ctxErr)...)
		}
		if record.Number <= 0 || strings.TrimSpace(record.Head) == "" {
			errs = append(errs, &InvalidInputError{Field: "armed", Message: "an armed merge names its pull request and the head it was armed on"})
			continue
		}
		pull, readErr := forge.GetPullRequest(ctx, repo, record.Number)
		switch {
		case errors.Is(readErr, ErrNotFound):
			continue
		case readErr != nil:
			errs = append(errs, readErr)
			still = append(still, record)
			continue
		case pull == nil:
			errs = append(errs, &IncompleteResponseError{Op: "GetPullRequest", Missing: "pull request"})
			still = append(still, record)
			continue
		case mergeLanded(pull) || strings.EqualFold(pull.State, "closed"):
			continue
		case pull.HeadSHA == record.Head:
			still = append(still, record)
			continue
		}
		disarmErr := forge.DisarmMerge(ctx, repo, record.Number)
		if disarmErr != nil && !errors.Is(disarmErr, ErrForgeUnsupported) && !errors.Is(disarmErr, ErrNotFound) {
			errs = append(errs, disarmErr)
			still = append(still, record)
			continue
		}
		disarmed = append(disarmed, record.Number)
	}
	return still, disarmed, errors.Join(errs...)
}
