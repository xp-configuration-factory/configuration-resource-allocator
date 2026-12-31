# ResourcePool / ResourceRequest — Design

A Kubernetes-native allocator for **shared, exhaustible cloud resources** (VPCs,
subnets, security groups) within a single AWS account / Control Plane. Modeled on
cert-manager's CertificateRequest pattern: a `ResourceRequest` is an inert *ask*;
a single authoritative `ResourcePool` *grants* it. No cross-Control-Plane
coordination.

## Locked design decisions

| Decision | Choice |
|----------|--------|
| Pool unit | **Fixed inventory** — admin-curated list of pre-existing resource IDs/CIDRs |
| Provisioning | **Allocation only** — no managed resources composed; the grant is surfaced in the request's status for a downstream consumer |
| Topology | **Single namespace** — pool and requests co-located; both `scope: Namespaced` |
| Request shape | **Homogeneous** — request asks for *one* item, gets the next available |
| Exhaustion | **Pending** until capacity appears |
| Reclamation | **Reclaim + auto-promote (FIFO)** — a deleted request frees its item; the oldest Pending request is promoted automatically. An item in `spec.withheld` is the exception: no other request gets it |
| Discovery | **`poolRef` label on the request**, which the pool selects by |
| Item shape | **Simple string** (resource ID or CIDR) |

**Combined exhaustion rule:** a Pending request is granted as soon as capacity
appears — from a reclaimed item that isn't withheld *or* from an admin expanding
`inventory`.

## Architecture

Two XRDs (Crossplane v2, namespaced), each with its own composition + Go function.
Communication is **bidirectional via required resources**: each function tells
Crossplane in its response which resources it needs, and Crossplane calls it again
with them. The pool is the *single writer* of the allocation ledger, so there is no
cross-controller race:

```
ResourcePool  ──requires ResourceRequests with the label poolRef=<own name>──►  reads its requests
     │                                                                          in the namespace
     │  writes ledger
     ▼
ResourcePool.status.allocations = { "<req-key>": "<item>" , ... }
     ▲
     │  requires the ResourcePool named in its poolRef label   (single pool, by name)
ResourceRequest  ──reads its own grant from pool.status──►  sets status.granted + condition
```

Allocation is **deterministic + sticky**: the pool function reads its *own*
prior `status.allocations` from observed state, retains still-valid grants,
reclaims freed ones, then fills free items that aren't withheld to ungranted
requests ordered by `(creationTimestamp, name)`. This prevents grant flapping across
reconciles.

### Discovery: the `poolRef` label (single source of truth)

A request declares its target pool via a **`poolRef` label** (e.g.
`metadata.labels.poolRef: account-pool`), *not* a spec field. That one label
drives both directions, so there is no duplicated/driftable reference:

- **Pool → its requests:** the pool function requires the `ResourceRequest`s in its
  own namespace that match the label `poolRef: <own-name>` (`MatchLabels` in the
  function's `ResourceSelector`). The function has to ask for them itself, because a
  static selector in the composition can't interpolate the pool's own name. It
  selects by label because the pool needs the *set* of its requests.
- **Request → its pool:** the request function reads its own `poolRef` label and
  requires the `ResourcePool` of that name in its own namespace (`MatchName`) — a
  single pool by name, **no label on the pool involved**.

Design constraints that forced this (all verified empirically):
- An **empty/omitted** `matchLabels` selector matches **nothing** in the
  render/test engine — "match all of kind" is not reliable, so precise label
  selection is used instead.
- A composition function **cannot set labels on its own XR** (Crossplane honors
  function-supplied *status* but not composite *metadata*), so the `poolRef`
  label is **user-supplied**, not auto-stamped. Confirmed: a status assertion
  passes while a metadata-label assertion fails in `up test`.
- `MatchName` returns at most one resource, so it fits request→pool but cannot
  express pool→requests (a set) — hence the asymmetry above.

> Caveat: pool names must be valid as a **label value** (≤63 chars, no `/`),
> since the pool name is carried in the `poolRef` label.

## API: ResourcePool

Shortened; the full schema is in
[`apis/resourcepool/definition.yaml`](../../apis/resourcepool/definition.yaml).

```yaml
apiVersion: apiextensions.crossplane.io/v2
kind: CompositeResourceDefinition
metadata:
  name: resourcepools.example.upbound.io
spec:
  group: example.upbound.io
  names:
    kind: ResourcePool
    plural: resourcepools
  scope: Namespaced
  versions:
  - name: v1alpha1
    referenceable: true
    served: true
    schema:
      openAPIV3Schema:
        type: object
        properties:
          spec:
            type: object
            required: [inventory]
            properties:
              inventory:
                type: array
                description: Admin-curated list of grantable resource IDs/CIDRs.
                items: { type: string }
              withheld:          # optional; an AWSResourcePoolSource sets it in its pool
                type: array
                description: Items of the inventory that are no longer granted. A request that has one keeps it.
                items: { type: string }
          status:
            type: object
            properties:
              allocations:
                type: object
                nullable: true   # cleared/empty ledger serializes to null; must validate
                description: Map of request key (namespace/name) -> granted item.
                additionalProperties: { type: string }
              available:
                type: array
                description: Inventory items that no request has and that aren't in spec.withheld.
                items: { type: string }
              total:        { type: integer }
              used:         { type: integer }
              availableCount: { type: integer }
              pending:      { type: integer }
```

### Example

```yaml
apiVersion: example.upbound.io/v1alpha1
kind: ResourcePool
metadata: { name: account-pool, namespace: platform }
spec:
  inventory:
  - vpc-0a1b2c
  - vpc-0d3e4f
```

## API: ResourceRequest

Shortened; the full schema is in
[`apis/resourcerequest/definition.yaml`](../../apis/resourcerequest/definition.yaml).

```yaml
apiVersion: apiextensions.crossplane.io/v2
kind: CompositeResourceDefinition
metadata:
  name: resourcerequests.example.upbound.io
spec:
  group: example.upbound.io
  names:
    kind: ResourceRequest
    plural: resourcerequests
  scope: Namespaced
  versions:
  - name: v1alpha1
    referenceable: true
    served: true
    schema:
      openAPIV3Schema:
        type: object
        # Target pool is set via the `poolRef` label, not a spec field.
        properties:
          spec:
            type: object
          status:
            type: object
            properties:
              granted: { type: string, description: Granted item; missing while pending. }
              phase:   { type: string, enum: [Granted, Pending] }
```

### Example

```yaml
apiVersion: example.upbound.io/v1alpha1
kind: ResourceRequest
metadata:
  name: team-a-req
  namespace: platform
  labels:
    poolRef: account-pool   # single source of truth (selector + lookup key)
spec: {}
```

## Status & conditions vocabulary

> **`Ready` is reserved by Crossplane** — the functions don't set it, and
> `function-auto-ready`, the last step of both pipelines, does. Neither API composes
> a resource, so it marks every pool and every request `Ready=True` at once: **a
> request that waits is Ready too.** The authoritative domain signal is therefore a
> custom condition (`Granted` on requests, `Exhausted` on pools) plus `status.phase`
> — the cert-manager idiom where `Ready` ≠ `Approved`/`Denied`.

**ResourcePool**
- `status.allocations` — map `<namespace>/<name>` → item (the ledger; source of truth)
- `status.available` — items that can be granted: no request has them, and they aren't
  in `spec.withheld`
- `status.total` / `used` / `availableCount` / `pending` — counts; `total` includes the
  withheld items, so it can be more than `used` + `availableCount`
- Condition `Exhausted=True` (reason `NoCapacity`) when `pending > 0`; else
  `Exhausted=False` (reason `CapacityAvailable`)

**ResourceRequest** (cert-manager style)
- `status.granted` — the item (set when granted, otherwise missing)
- `status.phase` — `Granted` | `Pending`
- Condition `Granted=True` (reason `Allocated`, message `granted vpc-0a1b2c from pool account-pool`)
- Condition `Granted=False` (reason `Pending`, message `no capacity in pool account-pool`)
- Condition `Granted=False` (reason `PoolNotFound`) when the `poolRef` label resolves to nothing
- Condition `Granted=False` (reason `NoPoolRef`) when the request has no `poolRef` label

## Pool function algorithm (`compose-resourcepool`)

```
input:
  name, namespace   of the pool
  inventory         spec.inventory
  withheld          spec.withheld, empty if the pool has none
  prior             status.allocations of the observed pool, {request key: item}
  requests          the required resources: ResourceRequests in the namespace with
                    the label poolRef = name

0. inventory   = inventory without duplicates, in its order
   requests    = requests whose namespace and poolRef are the pool's   (checked again)
   request key = <namespace>/<name>

1. keep the grants that are still valid:
   allocations = the entries of prior whose request exists and whose item is in inventory,
                 each item once; a withheld item, too, stays with its request

2. available   = the items of inventory that nobody has and that aren't in withheld,
                 in its order

3. waiting     = the requests without an allocation, the oldest first:
                 by creationTimestamp, then by name

4. for each request in waiting, while available has items:
   allocations[request key] = the first item of available, which leaves available

5. write the status:
   allocations, available
   total          = number of items in inventory, the withheld ones included
   used           = number of allocations
   availableCount = number of items in available
   pending        = number of requests still without an item
   condition Exhausted: True (NoCapacity) if pending > 0, else False (CapacityAvailable)
```

The function sets no other condition; `Ready` comes from `function-auto-ready`. The
algorithm is `allocate` in `functions/compose-resourcepool/allocate.go`.

Idempotent: while the inventory, the withheld items and the live requests stay the
same, so does the ledger. Reclaim and auto-promotion are a natural consequence of
step 1 (drop dead grants) + step 4 (fill from freed `available`). A withheld item
whose request is deleted doesn't get into `available`, so no other request gets it.

## Request function algorithm (`compose-resourcerequest`)

```
input:
  name, namespace   of the request
  poolRef           the request's label poolRef
  pool              the required resource: the ResourcePool named poolRef in the
                    namespace

no poolRef label           -> phase Pending, Granted=False (NoPoolRef)
pool doesn't exist         -> phase Pending, Granted=False (PoolNotFound)
item = pool.status.allocations["<namespace>/<name>"]
no item                    -> phase Pending, Granted=False (Pending)
item                       -> granted = item, phase Granted, Granted=True (Allocated)
```

The lookup is `resolve` in `functions/compose-resourcerequest/resolve.go`.

Eventual consistency: the pool reconciles and writes the ledger; the request
reconcile then observes its grant. For requests that come one at a time this takes a
few seconds. When many come at once, Crossplane's circuit breaker limits how often the
pool runs (its condition `Responsive` is then `False`, reason `WatchCircuitOpen`), and
some of them wait for about a minute.

## Compositions

**ResourcePool** (`apis/resourcepool/composition.yaml`)
```yaml
spec:
  mode: Pipeline
  compositeTypeRef: { apiVersion: example.upbound.io/v1alpha1, kind: ResourcePool }
  pipeline:
  - step: compose-resourcepool          # requires its requests, by label
    functionRef: { name: solutions-poolcompose-resourcepool }
  - step: crossplane-contrib-function-auto-ready   # marks XR Ready (no MRs to gate)
    functionRef: { name: crossplane-contrib-function-auto-ready }
```

**ResourceRequest** (`apis/resourcerequest/composition.yaml`)
```yaml
spec:
  mode: Pipeline
  compositeTypeRef: { apiVersion: example.upbound.io/v1alpha1, kind: ResourceRequest }
  pipeline:
  - step: compose-resourcerequest       # requires its pool, by name
    functionRef: { name: solutions-poolcompose-resourcerequest }
  - step: crossplane-contrib-function-auto-ready
    functionRef: { name: crossplane-contrib-function-auto-ready }
```

Both compositions declare **no static `requiredResources`** — selection depends
on the XR's own name/label, so each function returns its requirement in the response.
Crossplane satisfies it and calls the function again until the requirements no longer
change.

## Worked example

```
inventory: [vpc-A, vpc-B]
requests:  req-1 (t0), req-2 (t1), req-3 (t2)

reconcile 1 -> allocations {req-1: vpc-A, req-2: vpc-B}; req-3 Pending; Exhausted
delete req-1 -> reconcile: vpc-A freed -> req-3 (oldest pending) promoted
             -> allocations {req-2: vpc-B, req-3: vpc-A}; pending 0
expand inventory: [vpc-A, vpc-B, vpc-C] + new req-4
             -> allocations {req-2: vpc-B, req-3: vpc-A, req-4: vpc-C}
```

## Open micro-decisions (defaults chosen; flag to change)

1. **One item per request** (no `spec.count`). Add `count` later if multi-grant needed.
2. **Ledger key = `<namespace>/<name>`** (namespace-safe even though single-ns today).
3. **Duplicate inventory entries deduped**; removing an in-use item from inventory
   reclaims that grant: the request gets another free item, or waits if there is none.
4. **No TTL / expiry** on grants — a request keeps its item for as long as it exists,
   names the pool, and the item is in the inventory.

## Implementation and tests

- `apis/resourcepool/` + `apis/resourcerequest/`: the XRDs and compositions.
- `functions/compose-resourcepool/` (allocator) + `functions/compose-resourcerequest/`
  (grant reader), both in Go. The pure logic is in `allocate` and `resolve`.
- **Unit tests** of both functions: empty and partly filled pools, exhaustion, FIFO,
  sticky grants, reclaim and promotion, expansion, duplicates, removal of an in-use
  item, withheld items (held, freed, not in the inventory), requests of other pools
  and namespaces, grants of deleted requests. Run
  `up project build` first, which generates the Go models they import, and then
  `go test ./...` in the function's directory.
- **Composition tests**, `tests/test-resourcepool/` and `tests/test-resourcerequest/`:
  they render the compositions, required resources included. Run `up test run tests/*`.
- **End-to-end on a live control plane:** `tests/e2etest-resourcerequest/` waits until
  two requests have their items (`up test run tests/* --e2e`, needs an Upbound login).
  `tests/acid-test-pool.sh` runs the edge cases; the
  [functionality report](functionality-report.md) has its results.
