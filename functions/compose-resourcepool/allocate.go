package main

import (
	"cmp"
	"maps"
	"slices"
)

// ledger is who has which item of the pool.
type ledger struct {
	allocations map[string]string // item by the key of the request that has it
	available   []string          // the items that can be granted, in the order of the inventory
	total       int               // the items of the inventory, without duplicates
	pending     int               // the requests that wait for an item
}

// key identifies a request in the ledger. The ledger is the only record of who
// has what, so with another key every request would lose its item.
func (r resourceRequest) key() string { return r.namespace + "/" + r.name }

// allocate grants the items of the pool. A request keeps the item it has for as
// long as the request exists and the item is in the inventory. The free items go
// to the other requests, the oldest first, but for those that are withheld. The
// same input always gives the same ledger.
func allocate(in *input) ledger {
	var inventory []string
	inInventory := map[string]bool{}
	for _, item := range in.inventory {
		if !inInventory[item] {
			inInventory[item] = true
			inventory = append(inventory, item)
		}
	}

	// The lookup finds only the pool's own requests. It is checked again because a
	// request of another pool must never get an item. A pool without a namespace,
	// which only a local render accepts, has no requests.
	var requests []resourceRequest
	exists := map[string]bool{}
	for _, r := range in.requests {
		if in.namespace != "" && r.namespace == in.namespace && r.poolRef == in.name {
			requests = append(requests, r)
			exists[r.key()] = true
		}
	}

	// Sorted, so that the same request keeps the item in every run should two have
	// the same one.
	allocations := map[string]string{}
	taken := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(in.granted)) {
		item := in.granted[key]
		if exists[key] && inInventory[item] && !taken[item] {
			allocations[key] = item
			taken[item] = true
		}
	}

	withheld := map[string]bool{}
	for _, item := range in.withheld {
		withheld[item] = true
	}

	// Not nil when nothing is free: the status has an empty list then.
	available := []string{}
	for _, item := range inventory {
		if !taken[item] && !withheld[item] {
			available = append(available, item)
		}
	}

	pending := 0
	slices.SortFunc(requests, oldestFirst)
	for _, r := range requests {
		if _, ok := allocations[r.key()]; ok {
			continue
		}
		if len(available) == 0 {
			pending++
			continue
		}
		allocations[r.key()] = available[0]
		available = available[1:]
	}
	return ledger{allocations: allocations, available: available, total: len(inventory), pending: pending}
}

// oldestFirst orders requests by age, and those of the same age by name. One
// without a creationTimestamp comes last.
func oldestFirst(a, b resourceRequest) int {
	const last = "~" // sorts after every timestamp
	return cmp.Or(
		cmp.Compare(cmp.Or(a.created, last), cmp.Or(b.created, last)),
		cmp.Compare(a.name, b.name),
	)
}
