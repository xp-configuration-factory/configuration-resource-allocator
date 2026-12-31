package main

import (
	"fmt"

	"k8s.io/utils/ptr"

	fnv1 "github.com/crossplane/function-sdk-go/proto/v1"

	examplev1alpha1 "dev.upbound.io/models/io/upbound/example/v1alpha1"
)

// statusOf is the request's status by field path. While the request waits, granted
// is left out, not empty: that removes an item it had before, and other
// compositions take a granted that is there for an item.
func statusOf(in *input) map[string]any {
	if in.grant.item == "" {
		return map[string]any{"status.phase": string(examplev1alpha1.ResourceRequestStatusPhasePending)}
	}
	return map[string]any{
		"status.phase":   string(examplev1alpha1.ResourceRequestStatusPhaseGranted),
		"status.granted": in.grant.item,
	}
}

// grantedCondition is the condition that says whether the request has an item, and
// why not. Ready doesn't: a request that waits is Ready too.
func grantedCondition(in *input) *fnv1.Condition {
	c := &fnv1.Condition{
		Type:   "Granted",
		Status: fnv1.Status_STATUS_CONDITION_FALSE,
		Target: fnv1.Target_TARGET_COMPOSITE.Enum(),
	}
	switch {
	case in.poolRef == "":
		c.Reason = "NoPoolRef"
		c.Message = ptr.To("request has no 'poolRef' label naming a ResourcePool")
	case !in.grant.poolFound:
		c.Reason = "PoolNotFound"
		c.Message = ptr.To(fmt.Sprintf("pool '%s' not found in namespace '%s'", in.poolRef, in.namespace))
	case in.grant.item == "":
		c.Reason = "Pending"
		c.Message = ptr.To(fmt.Sprintf("no capacity in pool %s", in.poolRef))
	default:
		c.Status = fnv1.Status_STATUS_CONDITION_TRUE
		c.Reason = "Allocated"
		c.Message = ptr.To(fmt.Sprintf("granted %s from pool %s", in.grant.item, in.poolRef))
	}
	return c
}

// summary is the run's message for the user.
func summary(in *input) string {
	switch {
	case in.poolRef == "":
		return "missing poolRef label"
	case !in.grant.poolFound:
		return fmt.Sprintf("pool '%s' not found", in.poolRef)
	case in.grant.item == "":
		return fmt.Sprintf("pending in pool %s", in.poolRef)
	default:
		return fmt.Sprintf("granted %s", in.grant.item)
	}
}
