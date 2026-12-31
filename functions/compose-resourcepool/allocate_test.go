package main

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	testNamespace = "platform"
	testPool      = "account-pool"
)

// req is a request for an item of the pool under test.
func req(name, created string) resourceRequest {
	return resourceRequest{namespace: testNamespace, name: name, poolRef: testPool, created: created}
}

func TestAllocate(t *testing.T) {
	cases := map[string]struct {
		inventory []string
		withheld  []string
		granted   map[string]string
		requests  []resourceRequest
		want      ledger
	}{
		"EmptyPoolNoRequests": {
			want: ledger{allocations: map[string]string{}, available: []string{}},
		},
		"PartialFill": {
			inventory: []string{"vpc-a", "vpc-b"},
			requests:  []resourceRequest{req("req-1", "t0")},
			want: ledger{
				allocations: map[string]string{"platform/req-1": "vpc-a"},
				available:   []string{"vpc-b"},
				total:       2,
			},
		},
		"ExhaustionPending": {
			inventory: []string{"vpc-a", "vpc-b"},
			requests:  []resourceRequest{req("req-1", "t0"), req("req-2", "t1"), req("req-3", "t2")},
			want: ledger{
				allocations: map[string]string{"platform/req-1": "vpc-a", "platform/req-2": "vpc-b"},
				available:   []string{},
				total:       2,
				pending:     1,
			},
		},
		"OldestFirst": {
			inventory: []string{"vpc-a"},
			requests:  []resourceRequest{req("req-a-late", "t2"), req("req-b-early", "t1")},
			want: ledger{
				allocations: map[string]string{"platform/req-b-early": "vpc-a"},
				available:   []string{},
				total:       1,
				pending:     1,
			},
		},
		// Neither the order they come in nor its reverse is the order by name.
		"SameAgeByName": {
			inventory: []string{"vpc-a", "vpc-b"},
			requests:  []resourceRequest{req("b", "t0"), req("c", "t0"), req("a", "t0")},
			want: ledger{
				allocations: map[string]string{"platform/a": "vpc-a", "platform/b": "vpc-b"},
				available:   []string{},
				total:       2,
				pending:     1,
			},
		},
		"MissingCreationTimestampLast": {
			inventory: []string{"vpc-a"},
			requests:  []resourceRequest{req("a-without", ""), req("b-with", "2026-01-01T00:00:00Z")},
			want: ledger{
				allocations: map[string]string{"platform/b-with": "vpc-a"},
				available:   []string{},
				total:       1,
				pending:     1,
			},
		},
		// The new request is the older one, and still doesn't get the item.
		"GrantStays": {
			inventory: []string{"vpc-a", "vpc-b"},
			granted:   map[string]string{"platform/req-1": "vpc-a"},
			requests:  []resourceRequest{req("req-1", "t1"), req("req-2", "t0")},
			want: ledger{
				allocations: map[string]string{"platform/req-1": "vpc-a", "platform/req-2": "vpc-b"},
				available:   []string{},
				total:       2,
			},
		},
		"DeletedRequestFreesItsItem": {
			inventory: []string{"vpc-a", "vpc-b"},
			granted:   map[string]string{"platform/req-1": "vpc-a", "platform/req-2": "vpc-b"},
			requests:  []resourceRequest{req("req-2", "t1"), req("req-3", "t2")},
			want: ledger{
				allocations: map[string]string{"platform/req-2": "vpc-b", "platform/req-3": "vpc-a"},
				available:   []string{},
				total:       2,
			},
		},
		"GrantOfDeletedRequestDropped": {
			inventory: []string{"vpc-a", "vpc-b"},
			granted:   map[string]string{"platform/ghost": "vpc-a"},
			requests:  []resourceRequest{req("req-1", "t0")},
			want: ledger{
				allocations: map[string]string{"platform/req-1": "vpc-a"},
				available:   []string{"vpc-b"},
				total:       2,
			},
		},
		"NewItemGoesToWaitingRequest": {
			inventory: []string{"vpc-a", "vpc-b", "vpc-c"},
			granted:   map[string]string{"platform/req-1": "vpc-a", "platform/req-2": "vpc-b"},
			requests:  []resourceRequest{req("req-1", "t0"), req("req-2", "t1"), req("req-3", "t2")},
			want: ledger{
				allocations: map[string]string{
					"platform/req-1": "vpc-a", "platform/req-2": "vpc-b", "platform/req-3": "vpc-c",
				},
				available: []string{},
				total:     3,
			},
		},
		"DuplicateItemsCountOnce": {
			inventory: []string{"vpc-b", "vpc-b", "vpc-a", "vpc-b", "vpc-c"},
			requests:  []resourceRequest{req("req-1", "t0")},
			want: ledger{
				allocations: map[string]string{"platform/req-1": "vpc-b"},
				available:   []string{"vpc-a", "vpc-c"},
				total:       3,
			},
		},
		"ItemTakenOutOfTheInventory": {
			inventory: []string{"vpc-b"},
			granted:   map[string]string{"platform/req-1": "vpc-a"},
			requests:  []resourceRequest{req("req-1", "t0")},
			want: ledger{
				allocations: map[string]string{"platform/req-1": "vpc-b"},
				available:   []string{},
				total:       1,
			},
		},
		"WithheldItemStaysWithItsRequest": {
			inventory: []string{"vpc-a", "vpc-b"},
			withheld:  []string{"vpc-a"},
			granted:   map[string]string{"platform/req-1": "vpc-a"},
			requests:  []resourceRequest{req("req-1", "t1"), req("req-2", "t0")},
			want: ledger{
				allocations: map[string]string{"platform/req-1": "vpc-a", "platform/req-2": "vpc-b"},
				available:   []string{},
				total:       2,
			},
		},
		"WithheldItemOfDeletedRequestIsNotGranted": {
			inventory: []string{"vpc-a"},
			withheld:  []string{"vpc-a"},
			granted:   map[string]string{"platform/deleted": "vpc-a"},
			requests:  []resourceRequest{req("req-1", "t0")},
			want:      ledger{allocations: map[string]string{}, available: []string{}, total: 1, pending: 1},
		},
		"WithheldItemThatIsNotInTheInventory": {
			inventory: []string{"vpc-a"},
			withheld:  []string{"vpc-b"},
			requests:  []resourceRequest{req("req-1", "t0")},
			want: ledger{
				allocations: map[string]string{"platform/req-1": "vpc-a"},
				available:   []string{},
				total:       1,
			},
		},
		"RequestOfAnotherPool": {
			inventory: []string{"vpc-a", "vpc-b"},
			granted:   map[string]string{"platform/theirs": "vpc-a"},
			requests: []resourceRequest{
				{namespace: testNamespace, name: "theirs", poolRef: "other-pool", created: "t0"},
				req("mine", "t1"),
			},
			want: ledger{
				allocations: map[string]string{"platform/mine": "vpc-a"},
				available:   []string{"vpc-b"},
				total:       2,
			},
		},
		"RequestOfAnotherNamespace": {
			inventory: []string{"vpc-a"},
			requests: []resourceRequest{
				{namespace: "other-ns", name: "elsewhere", poolRef: testPool, created: "t0"},
				req("mine", "t1"),
			},
			want: ledger{
				allocations: map[string]string{"platform/mine": "vpc-a"},
				available:   []string{},
				total:       1,
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := allocate(&input{
				namespace: testNamespace,
				name:      testPool,
				inventory: tc.inventory,
				withheld:  tc.withheld,
				granted:   tc.granted,
				requests:  tc.requests,
			})
			if diff := cmp.Diff(tc.want, got, cmp.AllowUnexported(ledger{})); diff != "" {
				t.Errorf("ledger (-want +got):\n%s", diff)
			}
		})
	}
}

// A local render accepts a pool without a namespace.
func TestAllocateWithoutNamespace(t *testing.T) {
	got := allocate(&input{
		name:      testPool,
		inventory: []string{"vpc-a"},
		requests:  []resourceRequest{{name: "req-1", poolRef: testPool, created: "t0"}},
	})
	want := ledger{allocations: map[string]string{}, available: []string{"vpc-a"}, total: 1}
	if diff := cmp.Diff(want, got, cmp.AllowUnexported(ledger{})); diff != "" {
		t.Errorf("ledger (-want +got):\n%s", diff)
	}
}

// Go goes through a map in another order each time. The order shows when several
// requests have the same item in the observed ledger: only one can keep it.
func TestAllocateSameLedgerEveryRun(t *testing.T) {
	want := ledger{
		allocations: map[string]string{"platform/a": "vpc-a", "platform/b": "vpc-c", "platform/c": "vpc-b"},
		available:   []string{},
		total:       3,
	}
	for range 100 {
		got := allocate(&input{
			namespace: testNamespace,
			name:      testPool,
			inventory: []string{"vpc-a", "vpc-b", "vpc-c"},
			granted:   map[string]string{"platform/c": "vpc-a", "platform/a": "vpc-a", "platform/b": "vpc-a"},
			requests:  []resourceRequest{req("a", "t2"), req("b", "t1"), req("c", "t0")},
		})
		if diff := cmp.Diff(want, got, cmp.AllowUnexported(ledger{})); diff != "" {
			t.Fatalf("ledger (-want +got):\n%s", diff)
		}
	}
}
