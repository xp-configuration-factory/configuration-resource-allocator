package main

import (
	"fmt"

	"k8s.io/utils/ptr"

	fnv1 "github.com/crossplane/function-sdk-go/proto/v1"
)

// statusOf is the pool's status by field path. Every field is always there, also
// when it is empty or 0: allocations is where a ResourceRequest reads its item,
// and where the next run reads who has what.
func statusOf(in *input) map[string]any {
	l := in.ledger
	return map[string]any{
		"status.allocations":    l.allocations,
		"status.available":      l.available,
		"status.total":          l.total,
		"status.used":           len(l.allocations),
		"status.availableCount": len(l.available),
		"status.pending":        l.pending,
	}
}

// exhausted is the condition that says whether a request waits for an item. A
// pool whose items are all granted isn't exhausted until one more is asked for.
func exhausted(in *input) *fnv1.Condition {
	l := in.ledger
	c := &fnv1.Condition{Type: "Exhausted", Target: fnv1.Target_TARGET_COMPOSITE.Enum()}
	if l.pending > 0 {
		c.Status = fnv1.Status_STATUS_CONDITION_TRUE
		c.Reason = "NoCapacity"
		c.Message = ptr.To(fmt.Sprintf("%d request(s) pending; %d item(s) available of %d", l.pending, len(l.available), l.total))
	} else {
		c.Status = fnv1.Status_STATUS_CONDITION_FALSE
		c.Reason = "CapacityAvailable"
		c.Message = ptr.To(fmt.Sprintf("%d granted, %d available of %d", len(l.allocations), len(l.available), l.total))
	}
	return c
}

// summary is the run's message for the user.
func summary(in *input) string {
	l := in.ledger
	return fmt.Sprintf("granted %d, available %d, pending %d", len(l.allocations), len(l.available), l.pending)
}
