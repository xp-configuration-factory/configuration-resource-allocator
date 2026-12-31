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

// source is the observed AWSResourcePoolSource. Its status is that of the last
// run, whose result must never be taken for this one's.
func source(t *testing.T, spec map[string]any) *fnv1.Resource {
	t.Helper()
	return mustResource(t, map[string]any{
		"apiVersion": "example.upbound.io/v1alpha1",
		"kind":       "AWSResourcePoolSource",
		"metadata":   map[string]any{"name": "account-vpcs", "namespace": "team-a"},
		"spec":       spec,
		"status": map[string]any{
			"discovered":     []any{entry("vpc-of-the-last-run", nil)},
			"inventoryCount": 1, "drifted": []any{"vpc-0"}, "poolRef": "another-pool",
		},
	})
}

// observedPool is the composed pool. A nil status is none.
func observedPool(t *testing.T, status map[string]any) map[string]*fnv1.Resource {
	t.Helper()
	p := map[string]any{
		"apiVersion": "example.upbound.io/v1alpha1",
		"kind":       "ResourcePool",
		"metadata":   map[string]any{"name": "account-vpcs", "namespace": "team-a"},
		"spec":       map[string]any{"inventory": []any{"vpc-of-the-last-run"}},
	}
	if status != nil {
		p["status"] = status
	}
	return map[string]*fnv1.Resource{"pool": mustResource(t, p)}
}

// queried is the desired state as the query's step leaves it.
func queried(t *testing.T, status map[string]any) *fnv1.State {
	t.Helper()
	return &fnv1.State{Composite: mustResource(t, map[string]any{
		"apiVersion": "example.upbound.io/v1alpha1",
		"kind":       "AWSResourcePoolSource",
		"status":     status,
	})}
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
	two := []any{
		entry("vpc-b", map[string]any{"CidrBlock": "10.1.0.0/16"}),
		entry("vpc-a", map[string]any{"CidrBlock": "10.0.0.0/16"}),
	}
	inSync := func(message string) *fnv1.Condition {
		return &fnv1.Condition{Status: fnv1.Status_STATUS_CONDITION_FALSE, Reason: "InSync", Message: &message}
	}
	cases := map[string]struct {
		spec      map[string]any
		pool      map[string]*fnv1.Resource
		queried   map[string]any // the status that the query's step leaves
		inventory []any
		drifted   []any
		condition *fnv1.Condition
		result    string
	}{
		// The first run, before the pool exists.
		"InSync": {
			spec:      map[string]any{"region": "eu-central-1"},
			queried:   map[string]any{"discovered": two},
			inventory: []any{"vpc-b", "vpc-a"},
			drifted:   []any{},
			condition: inSync("2 item(s) discovered; inventory matches the query"),
			result:    "discovered 2 item(s), 0 drifted",
		},
		"ItemFieldPath": {
			spec:      map[string]any{"itemField": "properties.CidrBlock"},
			queried:   map[string]any{"discovered": two},
			inventory: []any{"10.1.0.0/16", "10.0.0.0/16"},
			drifted:   []any{},
			condition: inSync("2 item(s) discovered; inventory matches the query"),
			result:    "discovered 2 item(s), 0 drifted",
		},
		"ItemFieldEmpty": {
			spec:      map[string]any{"itemField": ""},
			queried:   map[string]any{"discovered": two},
			inventory: []any{"vpc-b", "vpc-a"},
			drifted:   []any{},
			condition: inSync("2 item(s) discovered; inventory matches the query"),
			result:    "discovered 2 item(s), 0 drifted",
		},
		// The pool's API requires the inventory, so it is there when it is empty.
		// The result of the last run, in the observed status, doesn't count.
		"NothingFound": {
			queried:   map[string]any{"discovered": nil},
			inventory: []any{},
			drifted:   []any{},
			condition: inSync("0 item(s) discovered; inventory matches the query"),
			result:    "discovered 0 item(s), 0 drifted",
		},
		"NoResult": {
			queried:   map[string]any{"earlier": "kept"},
			inventory: []any{},
			drifted:   []any{},
			condition: inSync("0 item(s) discovered; inventory matches the query"),
			result:    "discovered 0 item(s), 0 drifted",
		},
		"Drifted": {
			pool: observedPool(t, map[string]any{"allocations": map[string]any{
				"team-a/r1": "vpc-y", "team-a/r2": "vpc-a", "team-a/r3": "vpc-x",
			}}),
			queried:   map[string]any{"discovered": two},
			inventory: []any{"vpc-b", "vpc-a", "vpc-y", "vpc-x"},
			drifted:   []any{"vpc-y", "vpc-x"},
			condition: &fnv1.Condition{
				Status: fnv1.Status_STATUS_CONDITION_TRUE, Reason: "OrphanedGrants",
				Message: ptr.To("2 granted item(s) no longer returned by the query, retained in inventory: ['vpc-y', 'vpc-x']"),
			},
			result: "discovered 4 item(s), 2 drifted",
		},
		"PoolWithoutStatus": {
			pool:      observedPool(t, nil),
			queried:   map[string]any{"discovered": two},
			inventory: []any{"vpc-b", "vpc-a"},
			drifted:   []any{},
			condition: inSync("2 item(s) discovered; inventory matches the query"),
			result:    "discovered 2 item(s), 0 drifted",
		},
		"PoolWithNullLedger": {
			pool:      observedPool(t, map[string]any{"allocations": nil}),
			queried:   map[string]any{"discovered": two},
			inventory: []any{"vpc-b", "vpc-a"},
			drifted:   []any{},
			condition: inSync("2 item(s) discovered; inventory matches the query"),
			result:    "discovered 2 item(s), 0 drifted",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := run(t, &fnv1.RunFunctionRequest{
				Observed: &fnv1.State{Composite: source(t, tc.spec), Resources: tc.pool},
				Desired:  queried(t, tc.queried),
			})

			// The query's result stays, and the last run's values of the function's own
			// fields don't.
			status := map[string]any{"inventoryCount": len(tc.inventory), "drifted": tc.drifted, "poolRef": "account-vpcs"}
			for k, v := range tc.queried {
				status[k] = v
			}
			desired := queried(t, status)
			spec := map[string]any{"inventory": tc.inventory}
			if len(tc.drifted) > 0 {
				spec["withheld"] = tc.drifted
			}
			desired.Resources = map[string]*fnv1.Resource{
				// The name must not change: under another one Crossplane deletes the pool.
				// Readiness is left to a later step.
				"pool": mustResource(t, map[string]any{
					"apiVersion": "example.upbound.io/v1alpha1",
					"kind":       "ResourcePool",
					"metadata":   map[string]any{"name": "account-vpcs", "namespace": "team-a"},
					"spec":       spec,
				}),
			}
			tc.condition.Type = "Drifted"
			tc.condition.Target = fnv1.Target_TARGET_COMPOSITE.Enum()
			want := &fnv1.RunFunctionResponse{
				Desired:    desired,
				Conditions: []*fnv1.Condition{tc.condition},
				Results: []*fnv1.Result{{
					Severity: fnv1.Severity_SEVERITY_NORMAL, Message: tc.result,
					Target: fnv1.Target_TARGET_COMPOSITE.Enum(),
				}},
			}
			if diff := cmp.Diff(want, got, protocmp.Transform(), protocmp.IgnoreFields(&fnv1.RunFunctionResponse{}, "meta")); diff != "" {
				t.Errorf("response (-want +got):\n%s", diff)
			}
		})
	}
}

// What earlier pipeline steps desire is added to, never replaced.
func TestEarlierStepsAreKept(t *testing.T) {
	desired := queried(t, map[string]any{"discovered": []any{entry("vpc-a", nil)}, "drifted": []any{"vpc-0"}, "earlier": "kept"})
	desired.Resources = map[string]*fnv1.Resource{"earlier": mustResource(t, map[string]any{"apiVersion": "v1", "kind": "ConfigMap"})}
	rsp := run(t, &fnv1.RunFunctionRequest{Observed: &fnv1.State{Composite: source(t, nil)}, Desired: desired})
	for _, n := range []string{"earlier", "pool"} {
		if _, ok := rsp.GetDesired().GetResources()[n]; !ok {
			t.Errorf("%s isn't desired", n)
		}
	}
	want := map[string]any{
		"earlier":        "kept",
		"discovered":     []any{map[string]any{"identifier": "vpc-a", "properties": nil}},
		"inventoryCount": 1.0, "drifted": []any{}, "poolRef": "account-vpcs",
	}
	if diff := cmp.Diff(want, rsp.GetDesired().GetComposite().GetResource().AsMap()["status"]); diff != "" {
		t.Errorf("status (-want +got):\n%s", diff)
	}
}

// What can't be read is an error, not an empty result or ledger: the pool would
// lose items that are in use. On an error the desired state stays as it was.
func TestUnreadableInput(t *testing.T) {
	cases := map[string]struct {
		pool    map[string]*fnv1.Resource
		queried map[string]any
	}{
		"Ledger": {
			pool:    observedPool(t, map[string]any{"allocations": "broken"}),
			queried: map[string]any{"discovered": []any{entry("vpc-a", nil)}},
		},
		"QueryResult": {queried: map[string]any{"discovered": "broken"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rsp := run(t, &fnv1.RunFunctionRequest{
				Observed: &fnv1.State{Composite: source(t, nil), Resources: tc.pool},
				Desired:  queried(t, tc.queried),
			})
			if r := rsp.GetResults(); len(r) != 1 || r[0].GetSeverity() != fnv1.Severity_SEVERITY_FATAL {
				t.Errorf("results: want one Fatal, got %v", r)
			}
			if diff := cmp.Diff(queried(t, tc.queried), rsp.GetDesired(), protocmp.Transform()); diff != "" {
				t.Errorf("desired state (-want +got):\n%s", diff)
			}
		})
	}
}

// alsoPool builds a resource under the name that pool uses.
type alsoPool struct{ noValidate }

func (alsoPool) Build(*input) (built, error) {
	return built{resources: map[resource.Name]*resource.DesiredComposed{keyPool: resource.NewDesiredComposed()}}, nil
}

func TestSameResourceTwiceIsAnError(t *testing.T) {
	_, err := compose(&input{}, []component{pool{}, alsoPool{}}, nil)
	want := "more than one component builds the resource pool"
	if err == nil || err.Error() != want {
		t.Errorf("error: want %q, got %v", want, err)
	}
}
