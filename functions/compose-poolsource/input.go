package main

import (
	"cmp"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"

	"github.com/crossplane/function-sdk-go/errors"
	fnv1 "github.com/crossplane/function-sdk-go/proto/v1"
	"github.com/crossplane/function-sdk-go/request"

	examplev1alpha1 "dev.upbound.io/models/io/upbound/example/v1alpha1"
)

// input is everything a run needs, read once from the request and never
// changed.
type input struct {
	namespace string // the source's, and its pool's
	name      string // the source's, and its pool's

	itemField  string            // where the item is in an entry, a path with dots
	discovered []any             // the result of the query
	granted    map[string]string // the ledger of the composed pool: item by the key of the request that has it

	// inventory is what the pool is to hold. It follows from the fields above.
	inventory inventory
}

func newInput(req *fnv1.RunFunctionRequest) (*input, error) {
	oxr, err := request.GetObservedCompositeResource(req)
	if err != nil {
		return nil, errors.Wrap(err, "cannot get observed composite resource")
	}
	// Only the spec: the observed status is that of the last run.
	var spec examplev1alpha1.AWSResourcePoolSourceSpec
	if err := convertViaJSON(&spec, oxr.Resource.Object["spec"]); err != nil {
		return nil, errors.Wrap(err, "cannot convert the spec of the composite resource")
	}
	discovered, err := discoveredIn(req)
	if err != nil {
		return nil, err
	}
	granted, err := grantedIn(req)
	if err != nil {
		return nil, err
	}

	in := &input{
		namespace:  oxr.Resource.GetNamespace(),
		name:       oxr.Resource.GetName(),
		itemField:  cmp.Or(ptr.Deref(spec.ItemField, ""), "identifier"),
		discovered: discovered,
		granted:    granted,
	}
	in.inventory = buildInventory(in)
	return in, nil
}

// discoveredIn is the result of the query, which the pipeline step before wrote
// to the desired status. The observed status may still have the result of the
// last run. Nothing or null is an empty result.
func discoveredIn(req *fnv1.RunFunctionRequest) ([]any, error) {
	dxr, err := request.GetDesiredCompositeResource(req)
	if err != nil {
		return nil, errors.Wrap(err, "cannot get desired composite resource")
	}
	v, _, err := unstructured.NestedFieldNoCopy(dxr.Resource.Object, "status", "discovered")
	if err != nil {
		return nil, errors.Wrap(err, "cannot get status.discovered")
	}
	if v == nil {
		return nil, nil
	}
	discovered, ok := v.([]any)
	if !ok {
		return nil, errors.Errorf("status.discovered is not a list but %T", v)
	}
	return discovered, nil
}

// grantedIn is the ledger of the composed pool. There is none before the pool
// exists and has run, and null, which the API allows, is an empty one.
func grantedIn(req *fnv1.RunFunctionRequest) (map[string]string, error) {
	observed, err := request.GetObservedComposedResources(req)
	if err != nil {
		return nil, errors.Wrap(err, "cannot get observed composed resources")
	}
	o, ok := observed[keyPool]
	if !ok {
		return nil, nil
	}
	var p examplev1alpha1.ResourcePool
	if err := convertViaJSON(&p, o.Resource); err != nil {
		return nil, errors.Wrap(err, "cannot convert the observed ResourcePool")
	}
	return ptr.Deref(ptr.Deref(p.Status, examplev1alpha1.ResourcePoolStatus{}).Allocations, nil), nil
}
