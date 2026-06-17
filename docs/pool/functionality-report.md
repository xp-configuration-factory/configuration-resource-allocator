# Functionality Report — ResourcePool / ResourceRequest

Acid test of the composition logic, run against a **live** local control plane
(`kind-up-pool`, Crossplane v2.3.1), plus the pure-logic unit tests. Reconciles
are forced via an annotation poke so allocation *logic* is exercised
deterministically (auto-trigger latency is a separate property — the system also
self-heals on its own within the reconcile interval).

Harness: `tests/acid-test-pool.sh` · raw results: `/tmp/acid-results.tsv`

## Verdict

**30 / 30 live scenarios pass.** Grant, exhaustion, FIFO reclaim/promotion, sticky
grants, every inventory mutation, cross-pool and cross-namespace isolation,
lifecycle ordering, move-between-pools, drain-to-empty, and scale all behave as
designed.

Pure unit tests: **19/19 pass** (13 `allocate`, 6 `resolve`).

## Results by group

| ID | Scenario | Result |
|----|----------|:--:|
| **A — basic allocation** ||
| A1 | Pool with inventory, zero requests → `used=0, available=2, Exhausted=False` | ✅ |
| A2 | Single request → `Granted`, `Granted=True`, item surfaced | ✅ |
| A3 | Exact fill (2 req / 2 items) → `used=2, pending=0, Exhausted=False` | ✅ |
| A4 | Oversubscribe (3 req / 2 items) → `used=2, pending=1, Exhausted=True` | ✅ |
| **B — invariants** ||
| B1 | No double-grant: granted items all distinct | ✅ |
| B2 | Granted items are a subset of inventory | ✅ |
| B3 | Idempotent: allocations stable across repeated reconciles | ✅ |
| **C — reclaim & FIFO** ||
| C1 | Delete a granted request → freed item promoted to pending request | ✅ |
| C1b | After promote → `used=2, pending=0` | ✅ |
| C2 | FIFO: with cap 1, oldest request granted, rest pending | ✅ |
| C2b | FIFO promote: next-oldest granted when slot frees | ✅ |
| **D — sticky grants** ||
| D1 | Adding a new request when full doesn't disturb existing grants | ✅ |
| D2 | Deleting a *pending* request leaves grants untouched | ✅ |
| **E — inventory mutation** ||
| E1 | Expand inventory → previously-pending request granted | ✅ |
| E2 | Shrink removing an unused item → capacity drops, grants unaffected | ✅ |
| E3 | Shrink removing an in-use item, free item available → re-allocated | ✅ |
| E4 | Shrink removing an in-use item, none free → request goes pending | ✅ |
| E5 | Duplicate inventory entries deduped (`total` = unique count) | ✅ |
| **F — selection & isolation** ||
| F1 | Request with no `poolRef` label → `Pending/NoPoolRef`, not counted | ✅ |
| F2 | `poolRef` to a non-existent pool → `Pending` (PoolNotFound) | ✅ |
| F3 | Cross-pool: two pools each grant only their own requests | ✅ |
| F3b | Cross-pool: each pool `used=1` | ✅ |
| F4 | Cross-namespace: request in another ns not granted by the pool | ✅ |
| **G — lifecycle ordering** ||
| G1 | Request created *before* pool → `Pending`, then `Granted` once pool exists | ✅ |
| G2 | Move a request between pools by relabeling → new pool grants, old pool reclaims | ✅ |
| **H — scale** ||
| H1 | 5 items / 8 requests → 5 granted distinct, 3 pending | ✅ |
| H1b | Delete 2 granted → 2 oldest pending promoted | ✅ |
| **I — empty pool** ||
| I1 | Empty inventory + request → `total=0, pending=1, Exhausted=True`, request `Pending` | ✅ |
| **J — drain to empty** ||
| J1 | Delete the only granted request → `used=0, available=1, Exhausted=False` | ✅ |

## Notes

- **Validation runs only on a live API server.** `up test` and the unit tests
  render the function but never apply to a real control plane, so OpenAPI status
  validation isn't exercised there. The drain-to-empty path (J1) — where a pool's
  ledger is cleared — is therefore covered by the live acid test specifically.
  `status.allocations` is declared `nullable` so a cleared ledger validates.
- **Convergence is eventual**, within the composite reconcile interval, as
  expected for status-mediated coordination.

## What's solid

Allocation correctness, the no-double-grant invariant, deterministic + sticky
grants, FIFO reclaim/promotion, all four inventory-mutation cases, dedup,
no-`poolRef`/missing-pool handling, cross-pool and cross-namespace isolation,
request-before-pool ordering, move-between-pools, drain-to-empty, and scale (5/8)
all behave exactly as designed.
