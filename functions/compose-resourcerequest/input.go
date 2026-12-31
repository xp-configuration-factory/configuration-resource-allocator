package main

import (
	"k8s.io/utils/ptr"

	"github.com/crossplane/function-sdk-go/errors"
	fnv1 "github.com/crossplane/function-sdk-go/proto/v1"
	"github.com/crossplane/function-sdk-go/request"

	examplev1alpha1 "dev.upbound.io/models/io/upbound/example/v1alpha1"
)

// lookupPool is the name of the lookup for the request's ResourcePool.
const lookupPool = "pool"

// labelPoolRef is the label in which a ResourceRequest names its pool.
const labelPoolRef = "poolRef"

// input is everything a run needs, read once from the request and never
// changed.
type input struct {
	namespace string // the ResourceRequest's
	name      string // the ResourceRequest's
	poolRef   string // the pool it names, empty when it names none

	pools []resourcePool // what Crossplane found for lookups

	// lookups is what Crossplane is to look up, nothing without a poolRef. It has to
	// be the same in every run, also once the pool is there: Crossplane calls the
	// function again until its lookups no longer change.
	lookups map[string]*fnv1.ResourceSelector

	// grant is what the pool has for the request. It follows from the fields above.
	grant grant
}

// A resourcePool is what the request needs of a ResourcePool.
type resourcePool struct {
	namespace   string
	name        string
	allocations map[string]string // the pool's ledger: item by the key of the request that has it
}

func newInput(req *fnv1.RunFunctionRequest) (*input, error) {
	oxr, err := request.GetObservedCompositeResource(req)
	if err != nil {
		return nil, errors.Wrap(err, "cannot get observed composite resource")
	}
	required, err := request.GetRequiredResources(req)
	if err != nil {
		return nil, errors.Wrap(err, "cannot get required resources")
	}

	in := &input{
		namespace: oxr.Resource.GetNamespace(),
		name:      oxr.Resource.GetName(),
		poolRef:   oxr.Resource.GetLabels()[labelPoolRef],
	}
	for _, r := range required[lookupPool] {
		var pool examplev1alpha1.ResourcePool
		if err := convertViaJSON(&pool, r.Resource); err != nil {
			return nil, errors.Wrapf(err, "cannot convert ResourcePool %s", r.Resource.GetName())
		}
		in.pools = append(in.pools, resourcePool{
			namespace: r.Resource.GetNamespace(),
			name:      r.Resource.GetName(),
			// A pool that hasn't run yet has no status, and null, which the API allows,
			// is an empty ledger.
			allocations: ptr.Deref(ptr.Deref(pool.Status, examplev1alpha1.ResourcePoolStatus{}).Allocations, nil),
		})
	}
	if in.poolRef != "" {
		in.lookups = map[string]*fnv1.ResourceSelector{lookupPool: {
			ApiVersion: string(examplev1alpha1.ResourcePoolAPIVersionexampleUpboundIoV1Alpha1),
			Kind:       string(examplev1alpha1.ResourcePoolKindResourcePool),
			Match:      &fnv1.ResourceSelector_MatchName{MatchName: in.poolRef},
			Namespace:  ptr.To(in.namespace),
		}}
	}
	in.grant = resolve(in)
	return in, nil
}
