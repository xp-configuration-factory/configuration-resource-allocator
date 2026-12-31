package main

// grant is what the pool has for the request.
type grant struct {
	poolFound bool
	item      string // empty while the request waits
}

// key identifies the request in the pool's ledger. The pool writes the same key.
func (in *input) key() string { return in.namespace + "/" + in.name }

// resolve reads the request's grant from the ledger of its pool. The pool alone
// decides who gets an item.
func resolve(in *input) grant {
	// The lookup finds only the pool that the request names. It is checked again
	// because a pool serves the requests of its own namespace only. A request without
	// a namespace, which only a local render accepts, has no pool.
	for _, p := range in.pools {
		if in.namespace != "" && p.namespace == in.namespace && p.name == in.poolRef {
			return grant{poolFound: true, item: p.allocations[in.key()]}
		}
	}
	return grant{}
}
