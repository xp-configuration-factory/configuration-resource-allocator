// Package main generates the composition tests for ResourcePool. Every case is
// one render of a pool with its requests, and pins the pool's whole status.
package main

import (
	"fmt"
	"os"

	"sigs.k8s.io/yaml"

	metav1alpha1 "dev.upbound.io/models/io/upbound/dev/meta/v1alpha1"
)

func main() {
	tests := []metav1alpha1.CompositionTest{
		exhaustion(),
		noRequests(),
		grantStays(),
		grantReclaimed(),
		itemRemoved(),
		itemRemovedNoneFree(),
		withheldFreed(),
		withheldHeld(),
		oldestFirst(),
		sameAgeByName(),
		duplicateItems(),
		emptyInventory(),
		emptyInventoryNoRequests(),
		foreignRequests(),
	}
	out, err := yaml.Marshal(map[string]any{"items": tests})
	if err != nil {
		fmt.Fprintf(os.Stderr, "encoding YAML: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(string(out))
}

// exhaustion: the example's pool holds [vpc-0a1b2c, vpc-0d3e4f]. Three requests
// want an item: the two oldest get one, in the order of the inventory.
func exhaustion() metav1alpha1.CompositionTest {
	return testCase{
		name:      "test-resourcepool-exhaustion",
		xrPath:    "examples/resourcepool/example.yaml",
		pool:      "account-pool",
		namespace: "default",
		requests: []object{
			requestFor("account-pool", "default", "req-1", "2026-01-01T00:00:00Z"),
			requestFor("account-pool", "default", "req-2", "2026-01-01T00:00:01Z"),
			requestFor("account-pool", "default", "req-3", "2026-01-01T00:00:02Z"),
		},
		want: ledger{
			allocations:    map[string]string{"default/req-1": "vpc-0a1b2c", "default/req-2": "vpc-0d3e4f"},
			available:      []string{},
			total:          2,
			used:           2,
			availableCount: 0,
			pending:        1,
			exhausted:      noCapacity("1 request(s) pending; 0 item(s) available of 2"),
		},
	}.build()
}

func noRequests() metav1alpha1.CompositionTest {
	return testCase{
		name:      "test-resourcepool-no-requests",
		xrPath:    "examples/resourcepool/example.yaml",
		pool:      "account-pool",
		namespace: "default",
		want: ledger{
			allocations:    map[string]string{},
			available:      []string{"vpc-0a1b2c", "vpc-0d3e4f"},
			total:          2,
			used:           0,
			availableCount: 2,
			pending:        0,
			exhausted:      capacityAvailable("0 granted, 2 available of 2"),
		},
	}.build()
}

// grantStays: both items are granted already. The request that waits is older
// than the two that have them, and still gets nothing.
func grantStays() metav1alpha1.CompositionTest {
	return testCase{
		name:                "test-resourcepool-grant-stays",
		inventory:           []string{"subnet-1", "subnet-2"},
		observedAllocations: map[string]string{"team-a/newest": "subnet-1", "team-a/newer": "subnet-2"},
		requests: []object{
			request("oldest", "2026-01-01T00:00:00Z"),
			request("newer", "2026-01-01T00:00:01Z"),
			request("newest", "2026-01-01T00:00:02Z"),
		},
		want: ledger{
			allocations:    map[string]string{"team-a/newest": "subnet-1", "team-a/newer": "subnet-2"},
			available:      []string{},
			total:          2,
			used:           2,
			availableCount: 0,
			pending:        1,
			exhausted:      noCapacity("1 request(s) pending; 0 item(s) available of 2"),
		},
	}.build()
}

// grantReclaimed: the request "deleted" had subnet-1. Its grant leaves the
// ledger, and the item goes to the oldest of the two that wait.
func grantReclaimed() metav1alpha1.CompositionTest {
	return testCase{
		name:                "test-resourcepool-grant-reclaimed",
		inventory:           []string{"subnet-1", "subnet-2"},
		observedAllocations: map[string]string{"team-a/deleted": "subnet-1", "team-a/holder": "subnet-2"},
		requests: []object{
			request("waiting-second", "2026-01-01T00:00:02Z"),
			request("waiting-first", "2026-01-01T00:00:01Z"),
			request("holder", "2026-01-01T00:00:00Z"),
		},
		want: ledger{
			allocations:    map[string]string{"team-a/waiting-first": "subnet-1", "team-a/holder": "subnet-2"},
			available:      []string{},
			total:          2,
			used:           2,
			availableCount: 0,
			pending:        1,
			exhausted:      noCapacity("1 request(s) pending; 0 item(s) available of 2"),
		},
	}.build()
}

// itemRemoved: subnet-0 was granted and has been taken out of the inventory
// since.
func itemRemoved() metav1alpha1.CompositionTest {
	return testCase{
		name:                "test-resourcepool-item-removed",
		inventory:           []string{"subnet-1", "subnet-2", "subnet-3"},
		observedAllocations: map[string]string{"team-a/moved": "subnet-0", "team-a/holder": "subnet-1"},
		requests: []object{
			request("moved", "2026-01-01T00:00:00Z"),
			request("holder", "2026-01-01T00:00:01Z"),
		},
		want: ledger{
			allocations:    map[string]string{"team-a/moved": "subnet-2", "team-a/holder": "subnet-1"},
			available:      []string{"subnet-3"},
			total:          3,
			used:           2,
			availableCount: 1,
			pending:        0,
			exhausted:      capacityAvailable("2 granted, 1 available of 3"),
		},
	}.build()
}

func itemRemovedNoneFree() metav1alpha1.CompositionTest {
	return testCase{
		name:                "test-resourcepool-item-removed-none-free",
		inventory:           []string{"subnet-1"},
		observedAllocations: map[string]string{"team-a/moved": "subnet-0", "team-a/holder": "subnet-1"},
		requests: []object{
			request("moved", "2026-01-01T00:00:00Z"),
			request("holder", "2026-01-01T00:00:01Z"),
		},
		want: ledger{
			allocations:    map[string]string{"team-a/holder": "subnet-1"},
			available:      []string{},
			total:          1,
			used:           1,
			availableCount: 0,
			pending:        1,
			exhausted:      noCapacity("1 request(s) pending; 0 item(s) available of 1"),
		},
	}.build()
}

// withheldFreed: the request "deleted" had subnet-0, which is in the inventory
// only because it was granted. The request that waits doesn't get it.
func withheldFreed() metav1alpha1.CompositionTest {
	return testCase{
		name:                "test-resourcepool-withheld-freed",
		inventory:           []string{"subnet-1", "subnet-0"},
		withheld:            []string{"subnet-0"},
		observedAllocations: map[string]string{"team-a/deleted": "subnet-0", "team-a/holder": "subnet-1"},
		requests: []object{
			request("holder", "2026-01-01T00:00:00Z"),
			request("waiting", "2026-01-01T00:00:01Z"),
		},
		want: ledger{
			allocations:    map[string]string{"team-a/holder": "subnet-1"},
			available:      []string{},
			total:          2,
			used:           1,
			availableCount: 0,
			pending:        1,
			exhausted:      noCapacity("1 request(s) pending; 0 item(s) available of 2"),
		},
	}.build()
}

// withheldHeld: a withheld item stays with the request that has it, also when
// another item is free. subnet-0 is withheld as well, but nobody has it: it
// isn't available, and the new request gets the item after it.
func withheldHeld() metav1alpha1.CompositionTest {
	return testCase{
		name:                "test-resourcepool-withheld-held",
		inventory:           []string{"subnet-0", "subnet-1", "subnet-2", "subnet-3"},
		withheld:            []string{"subnet-2", "subnet-0"},
		observedAllocations: map[string]string{"team-a/holder": "subnet-2"},
		requests: []object{
			request("new", "2026-01-01T00:00:00Z"),
			request("holder", "2026-01-01T00:00:01Z"),
		},
		want: ledger{
			allocations:    map[string]string{"team-a/holder": "subnet-2", "team-a/new": "subnet-1"},
			available:      []string{"subnet-3"},
			total:          4,
			used:           2,
			availableCount: 1,
			pending:        0,
			exhausted:      capacityAvailable("2 granted, 1 available of 4"),
		},
	}.build()
}

// oldestFirst: by name the order would be a, b, c.
func oldestFirst() metav1alpha1.CompositionTest {
	return testCase{
		name:      "test-resourcepool-oldest-first",
		inventory: []string{"subnet-1", "subnet-2"},
		requests: []object{
			request("a", "2026-01-01T00:00:02Z"),
			request("b", "2026-01-01T00:00:01Z"),
			request("c", "2026-01-01T00:00:00Z"),
		},
		want: ledger{
			allocations:    map[string]string{"team-a/c": "subnet-1", "team-a/b": "subnet-2"},
			available:      []string{},
			total:          2,
			used:           2,
			availableCount: 0,
			pending:        1,
			exhausted:      noCapacity("1 request(s) pending; 0 item(s) available of 2"),
		},
	}.build()
}

// sameAgeByName: the render hands the requests over sorted by name, whatever
// their order here. So this fails for another tie-breaker than the name, and not
// for a missing one.
func sameAgeByName() metav1alpha1.CompositionTest {
	return testCase{
		name:      "test-resourcepool-same-age-by-name",
		inventory: []string{"subnet-1", "subnet-2"},
		requests: []object{
			request("c", "2026-01-01T00:00:00Z"),
			request("b", "2026-01-01T00:00:00Z"),
			request("a", "2026-01-01T00:00:00Z"),
		},
		want: ledger{
			allocations:    map[string]string{"team-a/a": "subnet-1", "team-a/b": "subnet-2"},
			available:      []string{},
			total:          2,
			used:           2,
			availableCount: 0,
			pending:        1,
			exhausted:      noCapacity("1 request(s) pending; 0 item(s) available of 2"),
		},
	}.build()
}

func duplicateItems() metav1alpha1.CompositionTest {
	return testCase{
		name:      "test-resourcepool-duplicate-items",
		inventory: []string{"subnet-2", "subnet-1", "subnet-2", "subnet-3", "subnet-1"},
		requests:  []object{request("only", "2026-01-01T00:00:00Z")},
		want: ledger{
			allocations:    map[string]string{"team-a/only": "subnet-2"},
			available:      []string{"subnet-1", "subnet-3"},
			total:          3,
			used:           1,
			availableCount: 2,
			pending:        0,
			exhausted:      capacityAvailable("1 granted, 2 available of 3"),
		},
	}.build()
}

func emptyInventory() metav1alpha1.CompositionTest {
	return testCase{
		name:      "test-resourcepool-empty-inventory",
		inventory: []string{},
		requests: []object{
			request("first", "2026-01-01T00:00:00Z"),
			request("second", "2026-01-01T00:00:01Z"),
		},
		want: ledger{
			allocations:    map[string]string{},
			available:      []string{},
			total:          0,
			used:           0,
			availableCount: 0,
			pending:        2,
			exhausted:      noCapacity("2 request(s) pending; 0 item(s) available of 0"),
		},
	}.build()
}

// emptyInventoryNoRequests: an empty pool that nobody asks for an item isn't
// exhausted.
func emptyInventoryNoRequests() metav1alpha1.CompositionTest {
	return testCase{
		name:      "test-resourcepool-empty-inventory-no-requests",
		inventory: []string{},
		want: ledger{
			allocations:    map[string]string{},
			available:      []string{},
			total:          0,
			used:           0,
			availableCount: 0,
			pending:        0,
			exhausted:      capacityAvailable("0 granted, 0 available of 0"),
		},
	}.build()
}

// foreignRequests: the two older requests aren't this pool's: one names another
// pool, the other is in another namespace. With one item in the pool, neither
// takes it, and neither is pending.
func foreignRequests() metav1alpha1.CompositionTest {
	return testCase{
		name:      "test-resourcepool-foreign-requests",
		inventory: []string{"subnet-1"},
		requests: []object{
			requestFor("address-pool", defaultNamespace, "other-pool", "2026-01-01T00:00:00Z"),
			requestFor(defaultPool, "team-b", "other-namespace", "2026-01-01T00:00:01Z"),
			request("own", "2026-01-01T00:00:02Z"),
		},
		want: ledger{
			allocations:    map[string]string{"team-a/own": "subnet-1"},
			available:      []string{},
			total:          1,
			used:           1,
			availableCount: 0,
			pending:        0,
			exhausted:      capacityAvailable("1 granted, 0 available of 1"),
		},
	}.build()
}
