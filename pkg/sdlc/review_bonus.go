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

package sdlc

import (
	"context"
	"errors"
	"strconv"
)

// MaxReviewRoundBonus bounds Delivery.ReviewRoundBonus. A person grants a
// task extra review rounds one at a time from the attention inbox; this is
// the ceiling past which "allow another round" is refused rather than turning
// into an unbounded budget nothing ever exhausts.
const MaxReviewRoundBonus = 5

// ReviewRoundBudgetExhaustedError reports a task whose review-round bonus is
// already at its maximum, so another round is refused.
type ReviewRoundBudgetExhaustedError struct {
	TaskID string
	Max    int
}

// Error implements the error interface.
func (e *ReviewRoundBudgetExhaustedError) Error() string {
	return "sdlc: review round bonus already at its maximum (" +
		strconv.Itoa(e.Max) + "): task=" + e.TaskID
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *ReviewRoundBudgetExhaustedError) Unwrap() error { return ErrInvalidInput }

// ExtendReviewRounds grants one task one more review round and returns the
// resulting bonus. The write is guarded by the record's version and re-applied
// on a conflict, so two grants made at once both count. It does not check that
// the task is parked: the delivery does not know, and the caller does.
func ExtendReviewRounds(ctx context.Context, deliveries DeliveryStore, tenantID, taskID string) (int, error) {
	for attempt := 1; ; attempt++ {
		delivery, err := extendableDelivery(ctx, deliveries, tenantID, taskID)
		if err != nil {
			return 0, err
		}
		delivery.ReviewRoundBonus++
		bonus := delivery.ReviewRoundBonus
		err = deliveries.UpdateDelivery(ctx, tenantID, delivery)
		if err == nil {
			return bonus, nil
		}
		if !errors.Is(err, ErrVersionConflict) || attempt >= deliveryWriteAttempts {
			return 0, err
		}
	}
}

// extendableDelivery reads the delivery a round can be granted on, or says why
// none can be.
//
// A TASK WITH NO DELIVERY IS REFUSED: it was stopped before its branch was cut,
// so it has spent no review round and a readmit gives it the whole budget.
func extendableDelivery(ctx context.Context, deliveries DeliveryStore, tenantID, taskID string) (*Delivery, error) {
	delivery, err := deliveries.GetDelivery(ctx, tenantID, taskID)
	if errors.Is(err, ErrNotFound) {
		return nil, &InvalidInputError{Field: "action", Message: "task " + taskID + " has had no review round to extend; readmit it instead"}
	}
	if err != nil {
		return nil, err
	}
	if delivery.ReviewRoundBonus >= MaxReviewRoundBonus {
		return nil, &ReviewRoundBudgetExhaustedError{TaskID: taskID, Max: MaxReviewRoundBonus}
	}
	return delivery, nil
}
