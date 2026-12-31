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

// pool is the observed ResourcePool. A nil status is none.
func pool(t *testing.T, inventory []any, status map[string]any) *fnv1.State {
	t.Helper()
	xr := map[string]any{
		"apiVersion": "example.upbound.io/v1alpha1",
		"kind":       "ResourcePool",
		"metadata":   map[string]any{"name": "subnet-pool", "namespace": "team-a"},
		"spec":       map[string]any{"inventory": inventory},
	}
	if status != nil {
		xr["status"] = status
	}
	return &fnv1.State{Composite: mustResource(t, xr)}
}

// found are ResourceRequests of the pool, as Crossplane hands them over.
func found(t *testing.T, createdByName map[string]any) map[string]*fnv1.Resources {
	t.Helper()
	items := &fnv1.Resources{}
	for name, created := range createdByName {
		items.Items = append(items.Items, mustResource(t, map[string]any{
			"apiVersion": "example.upbound.io/v1alpha1",
			"kind":       "ResourceRequest",
			"metadata": map[string]any{
				"name": name, "namespace": "team-a", "creationTimestamp": created,
				"labels": map[string]any{"poolRef": "subnet-pool"},
			},
			"spec": map[string]any{},
		}))
	}
	return map[string]*fnv1.Resources{"requests": items}
}

func run(t *testing.T, req *fnv1.RunFunctionRequest) *fnv1.RunFunctionResponse {
	t.Helper()
	rsp, err := (&Function{log: logging.NewNopLogger()}).RunFunction(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	return rsp
}

func statusIn(rsp *fnv1.RunFunctionResponse) any {
	return rsp.GetDesired().GetComposite().GetResource().AsMap()["status"]
}

// Each case is the whole response, but for the metadata.
func TestRunFunction(t *testing.T) {
	cases := map[string]struct {
		observed  *fnv1.State
		required  map[string]*fnv1.Resources
		status    map[string]any
		condition *fnv1.Condition
		result    string
	}{
		// The first call, before Crossplane has looked up the requests. The status
		// has all fields, also the empty ones.
		"NoRequests": {
			observed: pool(t, []any{}, nil),
			status: map[string]any{
				"allocations": map[string]any{}, "available": []any{},
				"total": 0.0, "used": 0.0, "availableCount": 0.0, "pending": 0.0,
			},
			condition: &fnv1.Condition{
				Status: fnv1.Status_STATUS_CONDITION_FALSE, Reason: "CapacityAvailable",
				Message: ptr.To("0 granted, 0 available of 0"),
			},
			result: "granted 0, available 0, pending 0",
		},
		"Granted": {
			observed: pool(t, []any{"subnet-1", "subnet-2", "subnet-3"}, map[string]any{
				"allocations": map[string]any{"team-a/holder": "subnet-2"},
			}),
			required: found(t, map[string]any{"holder": "2026-01-01T00:00:01Z", "new": "2026-01-01T00:00:00Z"}),
			status: map[string]any{
				"allocations": map[string]any{"team-a/holder": "subnet-2", "team-a/new": "subnet-1"},
				"available":   []any{"subnet-3"},
				"total":       3.0, "used": 2.0, "availableCount": 1.0, "pending": 0.0,
			},
			condition: &fnv1.Condition{
				Status: fnv1.Status_STATUS_CONDITION_FALSE, Reason: "CapacityAvailable",
				Message: ptr.To("2 granted, 1 available of 3"),
			},
			result: "granted 2, available 1, pending 0",
		},
		// The API allows null for the ledger. A request without a creationTimestamp
		// comes after the others.
		"Pending": {
			observed: pool(t, []any{"subnet-1"}, map[string]any{"allocations": nil}),
			required: found(t, map[string]any{
				"a": nil, "b": "2026-01-01T00:00:01Z", "c": "2026-01-01T00:00:00Z",
			}),
			status: map[string]any{
				"allocations": map[string]any{"team-a/c": "subnet-1"}, "available": []any{},
				"total": 1.0, "used": 1.0, "availableCount": 0.0, "pending": 2.0,
			},
			condition: &fnv1.Condition{
				Status: fnv1.Status_STATUS_CONDITION_TRUE, Reason: "NoCapacity",
				Message: ptr.To("2 request(s) pending; 0 item(s) available of 1"),
			},
			result: "granted 1, available 0, pending 2",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := run(t, &fnv1.RunFunctionRequest{Observed: tc.observed, RequiredResources: tc.required})

			tc.condition.Type = "Exhausted"
			tc.condition.Target = fnv1.Target_TARGET_COMPOSITE.Enum()
			want := &fnv1.RunFunctionResponse{
				// Readiness is left to a later step.
				Desired:    &fnv1.State{Composite: mustResource(t, map[string]any{"status": tc.status})},
				Conditions: []*fnv1.Condition{tc.condition},
				Results: []*fnv1.Result{{
					Severity: fnv1.Severity_SEVERITY_NORMAL, Message: tc.result,
					Target: fnv1.Target_TARGET_COMPOSITE.Enum(),
				}},
				// The same in every case. Without it Crossplane doesn't call the
				// function again with the requests.
				Requirements: &fnv1.Requirements{Resources: map[string]*fnv1.ResourceSelector{"requests": {
					ApiVersion: "example.upbound.io/v1alpha1",
					Kind:       "ResourceRequest",
					Match: &fnv1.ResourceSelector_MatchLabels{MatchLabels: &fnv1.MatchLabels{
						Labels: map[string]string{"poolRef": "subnet-pool"},
					}},
					Namespace: ptr.To("team-a"),
				}}},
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
		Observed: pool(t, []any{"subnet-1"}, nil),
		Desired: &fnv1.State{
			Composite: mustResource(t, map[string]any{"status": map[string]any{"earlier": "kept"}}),
			Resources: map[string]*fnv1.Resource{"earlier": mustResource(t, map[string]any{"apiVersion": "v1", "kind": "ConfigMap"})},
		},
	})
	if _, ok := rsp.GetDesired().GetResources()["earlier"]; !ok {
		t.Error("the resource of an earlier step isn't desired")
	}
	want := map[string]any{
		"earlier":     "kept",
		"allocations": map[string]any{}, "available": []any{"subnet-1"},
		"total": 1.0, "used": 0.0, "availableCount": 1.0, "pending": 0.0,
	}
	if diff := cmp.Diff(want, statusIn(rsp)); diff != "" {
		t.Errorf("status (-want +got):\n%s", diff)
	}
}

// A ledger that can't be read is an error, not an empty one: the pool would give
// away items that are in use.
func TestUnreadableLedger(t *testing.T) {
	earlier := &fnv1.State{Composite: mustResource(t, map[string]any{"status": map[string]any{"earlier": "kept"}})}
	rsp := run(t, &fnv1.RunFunctionRequest{
		Observed: pool(t, []any{"subnet-1"}, map[string]any{"allocations": "broken"}),
		Desired:  earlier,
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
