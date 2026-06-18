# Resource Allocator

A Kubernetes-native allocator for **shared, exhaustible resources** within a
single account / Control Plane — for example a fixed pool of pre-provisioned VPC
IDs, subnet IDs, CIDR blocks, or security groups that teams must draw from
without overlapping.

It is modeled on cert-manager's `CertificateRequest` pattern: a request is an
inert ask, and a single authoritative controller grants it. Here that controller
is a Crossplane composition function — no external coordinator, no cross-Control-
Plane state.

The pool's `inventory` can be **curated by hand** or **discovered live from the
cloud** — an optional provider-specific discovery layer (`AWSResourcePoolSource`,
with Azure/GCP to follow) keeps a pool's inventory in sync with the resources that
actually exist. See [Auto-discovering inventory](#auto-discovering-inventory).

## How it works

The allocation **kernel** is two Crossplane v2 (namespaced) composite resources;
an optional **discovery layer** sits on top:

| Kind | Layer | Role |
|------|-------|------|
| `ResourcePool` | kernel | Holds an `inventory` and is the **single writer** of a grant ledger in its `status`. |
| `ResourceRequest` | kernel | An inert request for **one** item from a pool, identified by a `poolRef` label. |
| `AWSResourcePoolSource` | discovery | Queries live AWS (read-only) and **composes a `ResourcePool`** of the same name whose `inventory` is the discovered resource IDs. |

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

## Auto-discovering inventory

Instead of hand-curating `inventory`, an `AWSResourcePoolSource` discovers live
AWS resources and feeds them into a `ResourcePool` for you. It runs
[`function-aws-query`](https://github.com/upbound/function-aws-query) (read-only)
in its pipeline, then composes a `ResourcePool` **of the same name** whose
inventory is the discovered identifiers. `ResourceRequest`s target that pool
exactly as above — they don't know the inventory was discovered.

```
AWSResourcePoolSource  ──function-aws-query──▶  status.discovered = [{identifier, properties}, …]
        │                                                    │
        │  composes (ownerRef)                               │ extract itemField + protect-grants drift
        ▼                                                    ▼
ResourcePool (same name)  ◀── spec.inventory = [vpc-…, vpc-…] ──┘
        ▲
        │  poolRef
ResourceRequest  ──▶  Granted
```

```yaml
apiVersion: example.upbound.io/v1alpha1
kind: AWSResourcePoolSource
metadata:
  name: account-vpcs
  namespace: default
spec:
  region: us-west-1
  parameters:
    typeName: "AWS::EC2::VPC"   # any Cloud Control type: ::Subnet, ::SecurityGroup, …
    hydrate: "false"            # identifiers only — fastest, least IAM
  # itemField: identifier       # default; e.g. properties.CidrBlock for CIDR pools
```

The extractor (`compose-poolsource`) is **provider-agnostic** — it works in opaque
strings via a configurable `itemField`, so an `AzureResourcePoolSource` (using
`function-azresourcegraph`) or a GCP equivalent reuses it unchanged; only the
query function and its spec differ.

### Drift policy: ProtectGrants

If a discovered item later vanishes from the query while it is still **granted**,
the source keeps it in inventory (so the live grant never flaps) and flags it via
`status.drifted` and a `Drifted` condition. Once the holding request is deleted,
the orphan drops out on the next reconcile.

### AWSResourcePoolSource API

| Field | Description |
|-------|-------------|
| `spec.region` | AWS region to query (**required**). |
| `spec.parameters` | Passthrough query params for `function-aws-query` (e.g. `typeName`, `hydrate`). |
| `spec.filters` | Optional query filters (`{name, values}`). |
| `spec.itemField` | Dot-path extracted per result to form an item. Default `identifier`. |
| `spec.driftPolicy` | `ProtectGrants` (default; only supported value in v1alpha1). |
| `status.discovered` | Raw query result. |
| `status.inventoryCount` / `poolRef` | Item count fed to the pool / composed pool name. |
| `status.drifted` | Granted items no longer returned by the query (retained). |
| condition `Drifted` | `True` (`OrphanedGrants`) when `status.drifted` is non-empty, else `False`. |

> Credentials are supplied to the query step as a `crossplane-system/aws-creds`
> Secret (AWS shared-credentials INI). See [`docs/source/local-run.md`](docs/source/local-run.md).

## Consuming a pool

[`examples/consumer/`](examples/consumer/) is a small **standalone** Upbound project
showing end-to-end usage: a `PooledSecurityGroup` draws one VPC id from a pool and
provisions an AWS `SecurityGroup` in that VPC — in a single apply.

```
PooledSecurityGroup
 ├─ ResourceRequest (poolRef)  ──▶  Granted vpc-…   (drawn from the pool)
 └─ SecurityGroup (vpcId = the granted VPC)
```

It is **not** packaged into, or installed with, the Resource Allocator — installing
the pool never rolls these resources out. Build and run it on its own
(`cd examples/consumer && up project run --local`). See its
[README](examples/consumer/README.md).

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
# pure unit tests for the allocation + extraction logic (no cluster needed)
cd functions/compose-resourcepool    && python -m pytest test_allocate.py
cd functions/compose-resourcerequest && python -m pytest test_resolve.py
cd functions/compose-poolsource      && python -m pytest test_build_inventory.py

# composition (render) tests
up test run "tests/*"

# live-cluster acid tests — edge-case scenarios against kind-up-pool
tests/acid-test-pool.sh      # pool kernel (30 scenarios)
tests/acid-test-source.sh    # AWSResourcePoolSource discovery layer (live AWS)
tests/acid-test-consumer.sh  # PooledSecurityGroup example consumer (live AWS)
```

> Note: the OpenAPI status-validation path only runs on a real API server, so some
> behaviors (e.g. a pool draining to zero grants) are covered by the live acid
> test rather than `up test`.

## More

Pool kernel (`ResourcePool` / `ResourceRequest`):
- [`docs/pool/design.md`](docs/pool/design.md) — architecture, allocation algorithm, design decisions.
- [`docs/pool/functionality-report.md`](docs/pool/functionality-report.md) — acid-test results.
- [`docs/pool/local-run.md`](docs/pool/local-run.md) — running and inspecting a local Control Plane.

Discovery layer (`AWSResourcePoolSource`):
- [`docs/source/design.md`](docs/source/design.md) — provider-agnostic discovery design, verified facts.
- [`docs/source/functionality-report.md`](docs/source/functionality-report.md) — acid-test results.
- [`docs/source/local-run.md`](docs/source/local-run.md) — running the AWS discovery layer.

Example consumer (`PooledSecurityGroup`):
- [`examples/consumer/README.md`](examples/consumer/README.md) — standalone project that draws a VPC from a pool and provisions a SecurityGroup in it.
