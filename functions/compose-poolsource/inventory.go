package main

import (
	"maps"
	"slices"
	"strings"
)

// inventory is what the pool is to hold.
type inventory struct {
	items   []string // what the query found, then the drifted items
	drifted []string // what is granted although the query no longer returns it
}

// buildInventory takes the items from the query's result, each once and in its
// order. An item that the pool has granted stays in the inventory also when the
// query no longer returns it: without it the pool would take the item from the
// request that has it. The same input always gives the same inventory.
func buildInventory(in *input) inventory {
	// Not nil when there are none: the pool's inventory and the status have an
	// empty list then.
	items, drifted := []string{}, []string{}
	seen := map[string]bool{}
	for _, entry := range in.discovered {
		// An entry without a usable item is left out.
		item, ok := dig(entry, in.itemField).(string)
		if ok && item != "" && !seen[item] {
			seen[item] = true
			items = append(items, item)
		}
	}

	// Sorted by request, so that the order of a map doesn't change the pool.
	for _, key := range slices.Sorted(maps.Keys(in.granted)) {
		if item := in.granted[key]; !seen[item] {
			seen[item] = true
			drifted = append(drifted, item)
		}
	}
	return inventory{items: append(items, drifted...), drifted: drifted}
}

// dig is the value at a path with dots, such as properties.CidrBlock. It is nil
// if a part of the path is missing or leads through something else than an
// object.
func dig(v any, path string) any {
	for _, field := range strings.Split(path, ".") {
		object, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = object[field]
	}
	return v
}
