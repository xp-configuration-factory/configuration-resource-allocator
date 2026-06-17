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
| Reclamation | **Reclaim + auto-promote (FIFO)** — a deleted request frees its item; the oldest Pending request is promoted automatically |
| Discovery | **`spec.poolRef` + fetch-all-and-filter** (no label hygiene required) |
| Item shape | **Simple string** (resource ID or CIDR) |

**Combined exhaustion rule:** a Pending request is granted as soon as capacity
appears — from a reclaimed item *or* from an admin expanding `inventory`.

## Architecture

Two XRDs (Crossplane v2, namespaced), each with its own composition + Python
function. Communication is **bidirectional via dynamic `require_resources`** —
the pool is the *single writer* of the allocation ledger, so there is no
cross-controller race:

```
ResourcePool  ──require_resources(match_labels={poolRef: <own-name>})──►  reads its requests
     │                                                                    in the namespace
     │  writes ledger
     ▼
ResourcePool.status.allocations = { "<req-key>": "<item>" , ... }
     ▲
     │  require_resources(match_name=<poolRef label>)   (single pool, by name)
ResourceRequest  ──reads its own grant from pool.status──►  sets status.granted + condition
```

Allocation is **deterministic + sticky**: the pool function reads its *own*
prior `status.allocations` from observed state, retains still-valid grants,
reclaims freed ones, then fills free items to ungranted requests ordered by
`(creationTimestamp, name)`. This prevents grant flapping across reconciles.

### Discovery: the `poolRef` label (single source of truth)

A request declares its target pool via a **`poolRef` label** (e.g.
`metadata.labels.poolRef: account-pool`), *not* a spec field. That one label
drives both directions, so there is no duplicated/driftable reference:

- **Pool → its requests:** the pool function issues a *dynamic*
  `require_resources(match_labels={poolRef: <own-name>}, namespace=<own-ns>)`.
  This must be dynamic (function-issued) because a static composition selector
  can't interpolate the pool's own name. `match_labels` is required because the
  pool needs the *set* of its requests.
- **Request → its pool:** the request function reads its own `poolRef` label and
  issues `require_resources(match_name=<poolRef>, namespace=<own-ns>)` — a single
  pool by name, **no labels involved**.

Design constraints that forced this (all verified empirically):
- An **empty/omitted** `matchLabels` selector matches **nothing** in the
  render/test engine — "match all of kind" is not reliable, so precise label
  selection is used instead.
- A composition function **cannot set labels on its own XR** (Crossplane honors
  function-supplied *status* but not composite *metadata*), so the `poolRef`
  label is **user-supplied**, not auto-stamped. Confirmed: a status assertion
  passes while a metadata-label assertion fails in `up test`.
- `match_name` returns exactly one resource, so it fits request→pool but cannot
  express pool→requests (a set) — hence the asymmetry above.

> Caveat: pool names must be valid as a **label value** (≤63 chars, no `/`),
> since the pool name is carried in the `poolRef` label.

## API: ResourcePool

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
                description: Inventory items not currently granted.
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
              granted: { type: string, description: Granted item; empty while pending. }
              phase:   { type: string, description: "Pending | Granted" }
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

> **`Ready` is reserved by Crossplane** — functions must not set it (the
> function-sdk-python `Condition` for `Ready` is owned by Crossplane / set by
> `function-auto-ready`). The authoritative domain signal is therefore a custom
> condition (`Granted` on requests, `Exhausted` on pools) plus `status.phase` —
> the exact cert-manager idiom where `Ready` ≠ `Approved`/`Denied`. We keep
> `function-auto-ready` in both pipelines; with zero composed resources it marks
> the XR `Ready=True` harmlessly. Conditions are written via
> `rsp.conditions.add()` with `target = TARGET_COMPOSITE` (v0.9.0 has no
> `response.set_conditions` helper).

**ResourcePool**
- `status.allocations` — map `<namespace>/<name>` → item (the ledger; source of truth)
- `status.available` — free items; `total` / `used` / `availableCount` / `pending` counts
- Condition `Exhausted=True` (reason `NoCapacity`) when `pending > 0`; else
  `Exhausted=False` (reason `CapacityAvailable`)

**ResourceRequest** (cert-manager style)
- `status.granted` — the item (set when granted)
- `status.phase` — `Granted` | `Pending`
- Condition `Granted=True` (reason `Allocated`, message `granted vpc-0a1b2c from pool account-pool`)
- Condition `Granted=False` (reason `Pending`, message `no capacity in pool account-pool`)
- Condition `Granted=False` (reason `PoolNotFound`) when the `poolRef` label resolves to nothing
- Condition `Granted=False` (reason `NoPoolRef`) when the request has no `poolRef` label

## Pool function algorithm (`compose-resourcepool`)

```
self      = observed XR (ResourcePool); read spec.inventory + observed status.allocations
require_resources("requests", kind=ResourceRequest,           # dynamic, by label
                  match_labels={poolRef: self.metadata.name}, namespace=self.ns)
requests  = get_required_resources(req, "requests")           # this pool's requests
mine      = [r for r in requests                              # defensive re-filter
             if r.metadata.namespace == self.ns
             and r.metadata.labels.poolRef == self.metadata.name]

inventory = dedupe(self.spec.inventory)                        # ordered
prior     = observed status.allocations or {}                  # {req-key: item}
live_keys = { key(r) for r in mine }                           # namespace/name

# 1. retain valid prior grants (request still exists AND item still in inventory)
allocations = { k: v for k, v in prior.items()
                if k in live_keys and v in inventory }

# 2. available = inventory minus retained, preserving inventory order
taken     = set(allocations.values())
available = [i for i in inventory if i not in taken]

# 3. ungranted live requests, FIFO by (creationTimestamp, name)
ungranted = sorted([r for r in mine if key(r) not in allocations],
                   key=lambda r: (r.metadata.creationTimestamp, r.metadata.name))

# 4. fill (auto-promote happens here: freed items are in `available`)
for r in ungranted:
    if not available: break
    allocations[key(r)] = available.pop(0)

# 5. write ledger + counts to self status
set_status(self, allocations=allocations, available=available,
            total=len(inventory), used=len(allocations),
            availableCount=len(available),
            pending=len(ungranted) - assigned_count)
set_condition(Ready=True, reason="Reconciled")
if pending_count > 0: set_condition(Exhausted=True, reason="NoCapacity")
```

Idempotent: same inventory + same set of live requests ⇒ same ledger. Reclaim and
auto-promotion are a natural consequence of step 1 (drop dead grants) + step 4
(fill from freed `available`).

## Request function algorithm (`compose-resourcerequest`)

```
self      = observed XR (ResourceRequest)
pool_name = self.metadata.labels.poolRef
if not pool_name:
    set_status(phase="Pending"); set_condition(Granted=False, reason="NoPoolRef"); return

require_resources("pool", kind=ResourcePool,                   # dynamic, single by name
                  match_name=pool_name, namespace=self.ns)
pools = get_required_resources(req, "pool")
pool  = first(p for p in pools if p.metadata.name == pool_name and p.ns == self.ns)

if pool is None:
    set_status(phase="Pending")
    set_condition(Granted=False, reason="PoolNotFound"); return

item = (pool.status.allocations or {}).get(key(self))          # namespace/name
if item:
    set_status(granted=item, phase="Granted")
    set_condition(Granted=True, reason="Allocated",
                  message=f"granted {item} from pool {pool_name}")
else:
    set_status(phase="Pending")
    set_condition(Granted=False, reason="Pending",
                  message=f"no capacity in pool {pool_name}")
```

Eventual consistency: the pool reconciles and writes the ledger; the request
reconcile then observes its grant. Convergence within a few reconcile cycles.

## Compositions

**ResourcePool** (`apis/resourcepool/composition.yaml`)
```yaml
spec:
  mode: Pipeline
  compositeTypeRef: { apiVersion: example.upbound.io/v1alpha1, kind: ResourcePool }
  pipeline:
  - step: compose-resourcepool          # selects requests dynamically (match_labels)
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
  - step: compose-resourcerequest       # fetches its pool dynamically (match_name)
    functionRef: { name: solutions-poolcompose-resourcerequest }
  - step: crossplane-contrib-function-auto-ready
    functionRef: { name: crossplane-contrib-function-auto-ready }
```

Both compositions declare **no static `requiredResources`** — selection depends
on the XR's own name/label, so each function issues its requirement dynamically
via `require_resources(...)`, which Crossplane satisfies and re-invokes until the
requirements stabilize.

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
   reclaims that grant (request returns to Pending) — treated same as item removal.
4. **No TTL / expiry** on grants — they live as long as the request does.

## Implementation status

Built and green:
- `apis/resourcepool/` + `apis/resourcerequest/` XRDs and compositions.
- `functions/compose-resourcepool/` (allocator) + `functions/compose-resourcerequest/`
  (grant reader). Pure logic factored into `allocate()` / `resolve()`.
- **Pure unit tests** (`pytest`, the correctness gate): 13 for `allocate`
  (empty, partial, exhaustion, FIFO, sticky, reclaim+auto-promote, expansion,
  dupes, in-use removal, cross-pool/ns isolation, stale-grant drop) + 6 for
  `resolve`. Run per-dir: `cd functions/<fn> && python -m pytest`.
- **Composition tests** (`up test run "tests/*"`): pool exhaustion (used 2 /
  pending 1 via dynamic `match_labels`) and request granted (via dynamic
  `match_name`). Both confirm the dynamic `require_resources` loop works.
- `up project build` succeeds.

Not yet done:
- **End-to-end on a live Control Plane** — confirm dynamic selection + eventual
  convergence (pool writes ledger → request observes grant) against a real API
  server, and re-confirm the empty-selector / metadata-label findings hold in
  production (they should, by design).
```
