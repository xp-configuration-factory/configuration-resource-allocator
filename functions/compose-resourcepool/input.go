package main

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"

	"github.com/crossplane/function-sdk-go/errors"
	fnv1 "github.com/crossplane/function-sdk-go/proto/v1"
	"github.com/crossplane/function-sdk-go/request"

	examplev1alpha1 "dev.upbound.io/models/io/upbound/example/v1alpha1"
)

// lookupRequests is the name of the lookup for the pool's ResourceRequests.
const lookupRequests = "requests"

// labelPoolRef is the label in which a ResourceRequest names its pool.
const labelPoolRef = "poolRef"

// input is everything a run needs, read once from the request and never
// changed.
type input struct {
	namespace string // the pool's
	name      string // the pool's

	inventory []string          // spec.inventory, which may have duplicates
	withheld  []string          // spec.withheld: items that are not granted anew
	granted   map[string]string // the ledger of the last run, from the pool's own status
	requests  []resourceRequest // what Crossplane found for lookups

	// lookups is what Crossplane is to look up. It has to be the same in every
	// run, also once the requests are there: Crossplane calls the function again
	// until its lookups no longer change.
	lookups map[string]*fnv1.ResourceSelector

	// ledger is who has which item now. It follows from the fields above.
	ledger ledger
}

// A resourceRequest is what the allocation needs of a ResourceRequest.
type resourceRequest struct {
	namespace string
	name      string
	poolRef   string
	created   string // the creationTimestamp, empty while there is none
}

func newInput(req *fnv1.RunFunctionRequest) (*input, error) {
	oxr, err := request.GetObservedCompositeResource(req)
	if err != nil {
		return nil, errors.Wrap(err, "cannot get observed composite resource")
	}
	var xr examplev1alpha1.ResourcePool
	if err := convertViaJSON(&xr, oxr.Resource); err != nil {
		return nil, errors.Wrap(err, "cannot convert composite resource")
	}
	required, err := request.GetRequiredResources(req)
	if err != nil {
		return nil, errors.Wrap(err, "cannot get required resources")
	}

	spec := ptr.Deref(xr.Spec, examplev1alpha1.ResourcePoolSpec{})
	in := &input{
		namespace: oxr.Resource.GetNamespace(),
		name:      oxr.Resource.GetName(),
		inventory: ptr.Deref(spec.Inventory, nil),
		withheld:  ptr.Deref(spec.Withheld, nil),
		// null, which the API allows, is an empty ledger.
		granted: ptr.Deref(ptr.Deref(xr.Status, examplev1alpha1.ResourcePoolStatus{}).Allocations, nil),
	}
	for _, r := range required[lookupRequests] {
		created, _, _ := unstructured.NestedString(r.Resource.Object, "metadata", "creationTimestamp")
		in.requests = append(in.requests, resourceRequest{
			namespace: r.Resource.GetNamespace(),
			name:      r.Resource.GetName(),
			poolRef:   r.Resource.GetLabels()[labelPoolRef],
			created:   created,
		})
	}
	in.lookups = map[string]*fnv1.ResourceSelector{lookupRequests: {
		ApiVersion: string(examplev1alpha1.ResourceRequestAPIVersionexampleUpboundIoV1Alpha1),
		Kind:       string(examplev1alpha1.ResourceRequestKindResourceRequest),
		Match: &fnv1.ResourceSelector_MatchLabels{MatchLabels: &fnv1.MatchLabels{
			Labels: map[string]string{labelPoolRef: in.name},
		}},
		Namespace: ptr.To(in.namespace),
	}}
	in.ledger = allocate(in)
	return in, nil
}
