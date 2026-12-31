// Package main generates the composition tests for ResourceRequest. The request
// names its pool in the poolRef label. The function asks for that pool and reads
// the request's own grant from the pool's ledger; a case supplies the pools as
// extra resources.
package main

import (
	"fmt"
	"os"

	"sigs.k8s.io/yaml"

	metav1alpha1 "dev.upbound.io/models/io/upbound/dev/meta/v1alpha1"
)

func main() {
	tests := []metav1alpha1.CompositionTest{
		granted(),
		noCapacity(),
		poolNotFound(),
		poolInOtherNamespace(),
		noPoolRef(),
	}
	out, err := yaml.Marshal(map[string]any{"items": tests})
	if err != nil {
		fmt.Fprintf(os.Stderr, "encoding YAML: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(string(out))
}

func granted() metav1alpha1.CompositionTest {
	return testCase{
		name:      "test-resourcerequest-granted",
		request:   "team-a-req",
		namespace: "default",
		labels:    map[string]string{"poolRef": "account-pool"},
		pools: []object{
			pool("account-pool", "default", map[string]string{
				"default/other-req":  "vpc-0d3e4f",
				"default/team-a-req": "vpc-0a1b2c",
			}),
			pool("other-pool", "default", map[string]string{"default/team-a-req": "vpc-0ffff0"}),
		},
		wantStatus: object{"granted": "vpc-0a1b2c", "phase": "Granted"},
		wantGranted: object{
			"type":    "Granted",
			"status":  "True",
			"reason":  "Allocated",
			"message": "granted vpc-0a1b2c from pool account-pool",
		},
	}.build()
}

// noCapacity: the pool has granted its items to others: one request in the same
// namespace, and one of the same name in another.
func noCapacity() metav1alpha1.CompositionTest {
	return testCase{
		name:      "test-resourcerequest-no-capacity",
		request:   "web",
		namespace: "team-a",
		labels:    map[string]string{"poolRef": "subnet-pool"},
		pools: []object{
			pool("subnet-pool", "team-a", map[string]string{"team-a/db": "subnet-1", "team-b/web": "subnet-2"}),
		},
		wantStatus: object{"phase": "Pending"},
		wantGranted: object{
			"type":    "Granted",
			"status":  "False",
			"reason":  "Pending",
			"message": "no capacity in pool subnet-pool",
		},
	}.build()
}

func poolNotFound() metav1alpha1.CompositionTest {
	return testCase{
		name:      "test-resourcerequest-pool-not-found",
		request:   "web",
		namespace: "team-a",
		labels:    map[string]string{"poolRef": "subnet-pool"},
		pools: []object{
			pool("address-pool", "team-a", map[string]string{"team-a/web": "10.0.0.0/24"}),
		},
		wantStatus: object{"phase": "Pending"},
		wantGranted: object{
			"type":    "Granted",
			"status":  "False",
			"reason":  "PoolNotFound",
			"message": "pool 'subnet-pool' not found in namespace 'team-a'",
		},
	}.build()
}

// poolInOtherNamespace: a pool serves the requests of its own namespace only.
func poolInOtherNamespace() metav1alpha1.CompositionTest {
	return testCase{
		name:      "test-resourcerequest-pool-in-other-namespace",
		request:   "web",
		namespace: "team-a",
		labels:    map[string]string{"poolRef": "subnet-pool"},
		pools: []object{
			pool("subnet-pool", "team-b", map[string]string{"team-a/web": "subnet-1"}),
		},
		wantStatus: object{"phase": "Pending"},
		wantGranted: object{
			"type":    "Granted",
			"status":  "False",
			"reason":  "PoolNotFound",
			"message": "pool 'subnet-pool' not found in namespace 'team-a'",
		},
	}.build()
}

func noPoolRef() metav1alpha1.CompositionTest {
	return testCase{
		name:      "test-resourcerequest-no-pool-ref",
		request:   "web",
		namespace: "team-a",
		labels:    map[string]string{"team": "web"},
		pools: []object{
			pool("subnet-pool", "team-a", map[string]string{"team-a/web": "subnet-1"}),
		},
		wantStatus: object{"phase": "Pending"},
		wantGranted: object{
			"type":    "Granted",
			"status":  "False",
			"reason":  "NoPoolRef",
			"message": "request has no 'poolRef' label naming a ResourcePool",
		},
	}.build()
}
