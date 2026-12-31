package main

import "testing"

const (
	testNamespace = "platform"
	testPool      = "account-pool"
)

func TestResolve(t *testing.T) {
	// ledger is that of the pool that the request names.
	ledger := func(allocations map[string]string) resourcePool {
		return resourcePool{namespace: testNamespace, name: testPool, allocations: allocations}
	}
	cases := map[string]struct {
		pools []resourcePool
		want  grant
	}{
		"PoolNotFound": {want: grant{}},
		"PoolInOtherNamespace": {
			pools: []resourcePool{{namespace: "other", name: testPool, allocations: map[string]string{"platform/req-1": "vpc-a"}}},
			want:  grant{},
		},
		"Granted": {
			pools: []resourcePool{ledger(map[string]string{"platform/req-1": "vpc-a"})},
			want:  grant{poolFound: true, item: "vpc-a"},
		},
		// A request of the same name in another namespace isn't this one.
		"GrantedToOthers": {
			pools: []resourcePool{ledger(map[string]string{"platform/req-2": "vpc-a", "other/req-1": "vpc-b"})},
			want:  grant{poolFound: true},
		},
		"NoLedger": {
			pools: []resourcePool{ledger(nil)},
			want:  grant{poolFound: true},
		},
		"OtherPoolFirst": {
			pools: []resourcePool{
				{namespace: testNamespace, name: "other-pool", allocations: map[string]string{"platform/req-1": "wrong"}},
				ledger(map[string]string{"platform/req-1": "vpc-a"}),
			},
			want: grant{poolFound: true, item: "vpc-a"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := resolve(&input{namespace: testNamespace, name: "req-1", poolRef: testPool, pools: tc.pools})
			if got != tc.want {
				t.Errorf("grant: want %+v, got %+v", tc.want, got)
			}
		})
	}
}

// Only a local render accepts a request without a namespace. No pool serves it.
func TestResolveWithoutNamespace(t *testing.T) {
	got := resolve(&input{name: "req-1", poolRef: testPool, pools: []resourcePool{
		{name: testPool, allocations: map[string]string{"/req-1": "vpc-a"}},
	}})
	if want := (grant{}); got != want {
		t.Errorf("grant: want %+v, got %+v", want, got)
	}
}
