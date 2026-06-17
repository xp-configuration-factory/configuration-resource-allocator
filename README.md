# Resource Allocator

A Kubernetes-native allocator for **shared, exhaustible resources** within a
single account / Control Plane — for example a fixed pool of pre-provisioned VPC
IDs, subnet IDs, CIDR blocks, or security groups that teams must draw from
without overlapping.

It is modeled on cert-manager's `CertificateRequest` pattern: a request is an
inert ask, and a single authoritative controller grants it. Here that controller
is a Crossplane composition function — no external coordinator, no cross-Control-
Plane state.

## How it works

Two Crossplane v2 (namespaced) composite resources:

| Kind | Role |
|------|------|
| `ResourcePool` | Holds an admin-curated `inventory` and is the **single writer** of a grant ledger in its `status`. |
| `ResourceRequest` | An inert request for **one** item from a pool, identified by a `poolRef` label. |

```
ResourcePool  ──selects its requests by the poolRef label──▶  computes allocations
     │                                                         (deterministic, sticky, FIFO)
     │  writes ledger
     ▼
ResourcePool.status.allocations = { "<ns>/<request>": "<item>", ... }
     ▲
     │  each request reads its own grant from the pool's status
ResourceRequest  ──▶  status.granted + a "Granted" condition
```

Because the pool is the only writer of the ledger, there is no cross-controller
race. Allocation is **deterministic** (same inputs → same ledger), **sticky**
(existing grants survive reconciles), and **FIFO** (oldest pending request wins a
freed slot). Coordination is status-mediated, so it is eventually consistent —
grants and reclaims converge within the reconcile interval.

## Usage

A request declares its target pool with a `poolRef` **label** (the single source
of truth — the pool selects on it, and the request reads it to find its grant).
The pool and its requests must live in the **same namespace**.

```yaml
# The pool — admin curates the inventory
apiVersion: example.upbound.io/v1alpha1
kind: ResourcePool
metadata:
  name: account-pool
  namespace: default
spec:
  inventory:
    - vpc-0a1b2c
    - vpc-0d3e4f
---
# A request — one item from account-pool
apiVersion: example.upbound.io/v1alpha1
kind: ResourceRequest
metadata:
  name: team-a-req
  namespace: default
  labels:
    poolRef: account-pool
spec: {}
```

Read the results:

```console
$ kubectl get resourcerequest -o custom-columns=\
NAME:.metadata.name,PHASE:.status.phase,GRANTED:.status.granted
NAME         PHASE     GRANTED
team-a-req   Granted   vpc-0a1b2c
team-b-req   Granted   vpc-0d3e4f
team-c-req   Pending   <none>      # pool exhausted

$ kubectl get resourcepool account-pool -o jsonpath='{.status}'
{"allocations":{"default/team-a-req":"vpc-0a1b2c","default/team-b-req":"vpc-0d3e4f"},
 "available":[],"total":2,"used":2,"availableCount":0,"pending":1}
```

Free a slot and the oldest pending request is promoted automatically; expand the
inventory and pending requests are granted:

```bash
kubectl delete resourcerequest team-a-req           # team-c-req auto-promoted
kubectl patch resourcepool account-pool --type=merge \
  -p '{"spec":{"inventory":["vpc-0a1b2c","vpc-0d3e4f","vpc-0e5f6a"]}}'
```

## API

### ResourcePool

| Field | Description |
|-------|-------------|
| `spec.inventory` | List of grantable item identifiers (deduped). Capacity = unique entries. |
| `status.allocations` | Ledger: `"<namespace>/<request>" → item`. |
| `status.available` | Items not currently granted. |
| `status.total` / `used` / `availableCount` / `pending` | Counts. |
| condition `Exhausted` | `True` (`NoCapacity`) when `pending > 0`, else `False`. |

### ResourceRequest

| Field | Description |
|-------|-------------|
| label `poolRef` | Name of the target `ResourcePool` in the same namespace (**required**). |
| `status.granted` | The granted item (empty while pending). |
| `status.phase` | `Granted` \| `Pending`. |
| condition `Granted` | `True`/`Allocated`, or `False` with reason `Pending` / `PoolNotFound` / `NoPoolRef`. |

> `Ready` is managed by Crossplane; the domain signal is the `Granted` /
> `Exhausted` conditions (cert-manager idiom: `Ready` ≠ `Granted`).

## Behavior

- **Exhaustion** — surplus requests stay `Pending`; the pool reports `Exhausted`.
- **Reclaim + auto-promotion** — deleting a granted request frees its item and the
  oldest pending request is promoted (FIFO).
- **Sticky grants** — adding/removing requests never reshuffles existing grants.
- **Inventory mutation** — expanding grants pending requests; removing an unused
  item lowers capacity; removing an **in-use** item reclaims that grant (the
  request is re-allocated to a free item, or goes pending).
- **Isolation** — requests are matched only within the pool's namespace and only
  if their `poolRef` names that pool; everything else is ignored.

### Constraints

- The pool reference lives in the `poolRef` **label**, so a pool name must be a
  valid label value (≤ 63 chars, no `/`).
- Pool and requests are co-located in one namespace.
- No `spec.count` — one item per request (v1alpha1).

## Install

Local development Control Plane (KIND):

```bash
up project run --local      # builds, creates a dev Control Plane, installs the package
```

Or install the built Configuration package onto an existing Control Plane:

```yaml
apiVersion: pkg.crossplane.io/v1
kind: Configuration
metadata:
  name: configuration-resource-allocator
spec:
  package: xpkg.upbound.io/solutions/pool:<version>
```

## Testing

```bash
# pure unit tests for the allocation logic (no cluster needed)
cd functions/compose-resourcepool   && python -m pytest test_allocate.py
cd functions/compose-resourcerequest && python -m pytest test_resolve.py

# composition (render) tests
up test run "tests/*"

# live-cluster acid test — 30 edge-case scenarios against kind-up-pool
tests/acid-test.sh
```

> Note: the OpenAPI status-validation path only runs on a real API server, so some
> behaviors (e.g. a pool draining to zero grants) are covered by the live acid
> test rather than `up test`.

## More

- [`DESIGN.md`](DESIGN.md) — architecture, allocation algorithm, design decisions.
- [`FUNCTIONALITY-REPORT.md`](FUNCTIONALITY-REPORT.md) — acid-test results (30/30).
- [`LOCAL-RUN.md`](LOCAL-RUN.md) — running and inspecting a local Control Plane.
