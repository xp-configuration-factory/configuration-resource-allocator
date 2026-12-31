package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/protobuf/testing/protocmp"
	"k8s.io/utils/ptr"

	"github.com/crossplane/function-sdk-go/logging"
	fnv1 "github.com/crossplane/function-sdk-go/proto/v1"
	"github.com/crossplane/function-sdk-go/resource"
)

func mustResource(t *testing.T, v any) *fnv1.Resource {
	t.Helper()
	bs, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return &fnv1.Resource{Resource: resource.MustStructJSON(string(bs))}
}

// observed is the ResourceRequest, which had an item before.
func observed(t *testing.T, labels map[string]any) *fnv1.State {
	t.Helper()
	return &fnv1.State{Composite: mustResource(t, map[string]any{
		"apiVersion": "example.upbound.io/v1alpha1",
		"kind":       "ResourceRequest",
		"metadata":   map[string]any{"name": "web", "namespace": "team-a", "labels": labels},
		"spec":       map[string]any{},
		"status":     map[string]any{"phase": "Granted", "granted": "subnet-0"},
	})}
}

// found is the ResourcePool, as Crossplane hands it over. A nil status is none.
func found(t *testing.T, status map[string]any) map[string]*fnv1.Resources {
	t.Helper()
	pool := map[string]any{
		"apiVersion": "example.upbound.io/v1alpha1",
		"kind":       "ResourcePool",
		"metadata":   map[string]any{"name": "subnet-pool", "namespace": "team-a"},
		"spec":       map[string]any{"inventory": []any{"subnet-1"}},
	}
	if status != nil {
		pool["status"] = status
	}
	return map[string]*fnv1.Resources{"pool": {Items: []*fnv1.Resource{mustResource(t, pool)}}}
}

func run(t *testing.T, req *fnv1.RunFunctionRequest) *fnv1.RunFunctionResponse {
	t.Helper()
	rsp, err := (&Function{log: logging.NewNopLogger()}).RunFunction(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	return rsp
}

// Each case is the whole response, but for the metadata.
func TestRunFunction(t *testing.T) {
	named := map[string]any{"poolRef": "subnet-pool"}
	// The same in every case with a poolRef. Without it Crossplane doesn't call the
	// function again with the pool.
	lookup := &fnv1.Requirements{Resources: map[string]*fnv1.ResourceSelector{"pool": {
		ApiVersion: "example.upbound.io/v1alpha1",
		Kind:       "ResourcePool",
		Match:      &fnv1.ResourceSelector_MatchName{MatchName: "subnet-pool"},
		Namespace:  ptr.To("team-a"),
	}}}
	pending := map[string]any{"phase": "Pending"}
	noCapacity := &fnv1.Condition{
		Status: fnv1.Status_STATUS_CONDITION_FALSE, Reason: "Pending",
		Message: ptr.To("no capacity in pool subnet-pool"),
	}
	noPoolRef := &fnv1.Condition{
		Status: fnv1.Status_STATUS_CONDITION_FALSE, Reason: "NoPoolRef",
		Message: ptr.To("request has no 'poolRef' label naming a ResourcePool"),
	}

	cases := map[string]struct {
		labels       map[string]any
		required     map[string]*fnv1.Resources
		status       map[string]any
		condition    *fnv1.Condition
		result       string
		requirements *fnv1.Requirements
	}{
		"NoPoolRef": {
			labels: map[string]any{"team": "web"},
			status: pending, condition: noPoolRef, result: "missing poolRef label",
		},
		"EmptyPoolRef": {
			labels: map[string]any{"poolRef": ""},
			status: pending, condition: noPoolRef, result: "missing poolRef label",
		},
		// Also the first call, before Crossplane has looked up the pool.
		"PoolNotFound": {
			labels: named,
			status: pending,
			condition: &fnv1.Condition{
				Status: fnv1.Status_STATUS_CONDITION_FALSE, Reason: "PoolNotFound",
				Message: ptr.To("pool 'subnet-pool' not found in namespace 'team-a'"),
			},
			result:       "pool 'subnet-pool' not found",
			requirements: lookup,
		},
		"Granted": {
			labels:   named,
			required: found(t, map[string]any{"allocations": map[string]any{"team-a/web": "subnet-1"}}),
			status:   map[string]any{"phase": "Granted", "granted": "subnet-1"},
			condition: &fnv1.Condition{
				Status: fnv1.Status_STATUS_CONDITION_TRUE, Reason: "Allocated",
				Message: ptr.To("granted subnet-1 from pool subnet-pool"),
			},
			result:       "granted subnet-1",
			requirements: lookup,
		},
		"GrantedToOthers": {
			labels:   named,
			required: found(t, map[string]any{"allocations": map[string]any{"team-a/db": "subnet-1"}}),
			status:   pending, condition: noCapacity, result: "pending in pool subnet-pool", requirements: lookup,
		},
		"PoolWithoutStatus": {
			labels:   named,
			required: found(t, nil),
			status:   pending, condition: noCapacity, result: "pending in pool subnet-pool", requirements: lookup,
		},
		// The API allows null for the ledger.
		"NullLedger": {
			labels:   named,
			required: found(t, map[string]any{"allocations": nil}),
			status:   pending, condition: noCapacity, result: "pending in pool subnet-pool", requirements: lookup,
		},
		"EmptyItem": {
			labels:   named,
			required: found(t, map[string]any{"allocations": map[string]any{"team-a/web": ""}}),
			status:   pending, condition: noCapacity, result: "pending in pool subnet-pool", requirements: lookup,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := run(t, &fnv1.RunFunctionRequest{Observed: observed(t, tc.labels), RequiredResources: tc.required})

			tc.condition.Type = "Granted"
			tc.condition.Target = fnv1.Target_TARGET_COMPOSITE.Enum()
			want := &fnv1.RunFunctionResponse{
				// Readiness is left to a later step.
				Desired:    &fnv1.State{Composite: mustResource(t, map[string]any{"status": tc.status})},
				Conditions: []*fnv1.Condition{tc.condition},
				Results: []*fnv1.Result{{
					Severity: fnv1.Severity_SEVERITY_NORMAL, Message: tc.result,
					Target: fnv1.Target_TARGET_COMPOSITE.Enum(),
				}},
				Requirements: tc.requirements,
			}
			if diff := cmp.Diff(want, got, protocmp.Transform(), protocmp.IgnoreFields(&fnv1.RunFunctionResponse{}, "meta")); diff != "" {
				t.Errorf("response (-want +got):\n%s", diff)
			}
		})
	}
}

// What earlier pipeline steps desire is added to, never replaced.
func TestEarlierStepsAreKept(t *testing.T) {
	rsp := run(t, &fnv1.RunFunctionRequest{
		Observed: observed(t, map[string]any{"poolRef": "subnet-pool"}),
		Desired: &fnv1.State{
			Composite: mustResource(t, map[string]any{"status": map[string]any{"earlier": "kept"}}),
			Resources: map[string]*fnv1.Resource{"earlier": mustResource(t, map[string]any{"apiVersion": "v1", "kind": "ConfigMap"})},
		},
	})
	if _, ok := rsp.GetDesired().GetResources()["earlier"]; !ok {
		t.Error("the resource of an earlier step isn't desired")
	}
	want := map[string]any{"earlier": "kept", "phase": "Pending"}
	if diff := cmp.Diff(want, rsp.GetDesired().GetComposite().GetResource().AsMap()["status"]); diff != "" {
		t.Errorf("status (-want +got):\n%s", diff)
	}
}

// A ledger that can't be read is an error, not an empty one: the request would lose
// an item that it still has.
func TestUnreadableLedger(t *testing.T) {
	earlier := &fnv1.State{Composite: mustResource(t, map[string]any{"status": map[string]any{"earlier": "kept"}})}
	rsp := run(t, &fnv1.RunFunctionRequest{
		Observed:          observed(t, map[string]any{"poolRef": "subnet-pool"}),
		Desired:           earlier,
		RequiredResources: found(t, map[string]any{"allocations": "broken"}),
	})
	if r := rsp.GetResults(); len(r) != 1 || r[0].GetSeverity() != fnv1.Severity_SEVERITY_FATAL {
		t.Errorf("results: want one Fatal, got %v", r)
	}
	if diff := cmp.Diff(earlier, rsp.GetDesired(), protocmp.Transform()); diff != "" {
		t.Errorf("desired state (-want +got):\n%s", diff)
	}
}

// configMap builds a resource. Two of them build the same one.
type configMap struct{ noValidate }

func (configMap) Build(*input) (built, error) {
	return built{resources: map[resource.Name]*resource.DesiredComposed{"config": resource.NewDesiredComposed()}}, nil
}

func TestSameResourceTwiceIsAnError(t *testing.T) {
	_, err := compose(&input{}, []component{configMap{}, configMap{}}, nil)
	want := "more than one component builds the resource config"
	if err == nil || err.Error() != want {
		t.Errorf("error: want %q, got %v", want, err)
	}
}
