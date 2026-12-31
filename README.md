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
freed slot). Coordination is status-mediated, so it is eventually consistent; see
[How fast](#how-fast).

## Before you rely on a grant

**`Ready` doesn't mean granted.** A request that waits for an item is `Ready` too:
`Ready` says only that Crossplane has processed it. Wait for the condition
`Granted`, and read the item from `status.granted`, which is missing while the
request waits:

```bash
kubectl wait --for=condition=Granted resourcerequest/team-a-req --timeout=5m
kubectl get resourcerequest team-a-req -o jsonpath='{.status.granted}'
```

**A grant isn't for ever.** A request keeps its item for as long as the request
exists, names the pool, and the item is in the pool's inventory. It loses the item
when

- the item is taken out of `spec.inventory`: the request gets another free item, or
  waits if there is none. An `AWSResourcePoolSource` doesn't do this to an item that is
  granted, see [Drift policy](#drift-policy-protectgrants);
- the pool is deleted, or the `AWSResourcePoolSource` that made it: the request
  waits. The pool's status is the only record of who has what, so a pool that is
  made again may grant the request another item;
- the request's `poolRef` label is changed to another pool.

The package doesn't know what was built on an item, and neither asks nor warns
before it takes the item away. Whatever uses `status.granted` has to cope with a
change, or you have to prevent one: check `status.allocations` before you take an
item out of a pool or delete the pool.

**Nothing is reserved in the cloud.** An item is a plain string. The package doesn't
check that it exists or that nobody else uses it. Two pools with the same item in
their inventories grant it twice.

### How fast

Requests that come one at a time usually have their item within a few seconds. When
many come at once, some are granted immediately and the rest after about a minute:
Crossplane's circuit breaker limits how often a pool runs. The pool's condition
`Responsive` is then `False` with the reason `WatchCircuitOpen`, and it passes by
itself. A freed item, too, may take up to about a minute to reach the next request in
line.

## Usage

A request declares its target pool with a `poolRef` **label** (the single source
of truth — the pool selects on it, and the request reads it to find its grant).
The pool and its requests must live in the **same namespace**.

```yaml
# The pool — an admin curates the inventory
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

Read the results, here with two more requests, `team-b-req` and `team-c-req`:

```console
$ kubectl get resourcerequest -o custom-columns=\
NAME:.metadata.name,PHASE:.status.phase,GRANTED:.status.granted
NAME         PHASE     GRANTED
team-a-req   Granted   vpc-0a1b2c
team-b-req   Granted   vpc-0d3e4f
team-c-req   Pending   <none>      # pool exhausted

$ kubectl get resourcepool account-pool -o jsonpath='{.status.allocations}'
{"default/team-a-req":"vpc-0a1b2c","default/team-b-req":"vpc-0d3e4f"}
```

A plain `kubectl get resourcerequest` shows the pool, the phase and the item of each
request, and `kubectl get resourcepool` how many items are used and free, and how
many requests wait.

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
| `spec.withheld` | Items of the inventory that are no longer granted. A request that has one keeps it. An `AWSResourcePoolSource` lists [drifted items](#drift-policy-protectgrants) here. |
| `status.allocations` | Ledger: `"<namespace>/<request>" → item`. |
| `status.available` | Items that can be granted: no request has them, and they aren't in `spec.withheld`. |
| `status.total` / `used` / `availableCount` / `pending` | Counts. |
| condition `Exhausted` | `True` (`NoCapacity`) when `pending > 0`, else `False`. |

### ResourceRequest

| Field | Description |
|-------|-------------|
| label `poolRef` | Name of the target `ResourcePool` in the same namespace (**required**). |
| `status.granted` | The granted item. Missing while the request waits. It [can change](#before-you-rely-on-a-grant). |
| `status.phase` | `Granted` \| `Pending`. |
| condition `Granted` | `True`/`Allocated`, or `False` with reason `Pending` / `PoolNotFound` / `NoPoolRef`. |

> `Ready` is managed by Crossplane. `Granted` says whether a request has an item, and
> `Exhausted` whether requests wait for one (cert-manager idiom: `Ready` ≠ `Granted`).

## Behavior

- **Exhaustion** — surplus requests stay `Pending`; the pool reports `Exhausted`.
- **Reclaim + auto-promotion** — deleting a granted request frees its item and the
  oldest pending request is promoted (FIFO). An item in `spec.withheld` is the
  exception: it goes to no other request.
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
- One item per request; there is no field for a number of items (v1alpha1).

## Auto-discovering inventory

Instead of hand-curating `inventory`, an `AWSResourcePoolSource` discovers live
AWS resources and feeds them into a `ResourcePool` for you. It runs
[`function-aws-query`](https://github.com/upbound/function-aws-query) (read-only)
in its pipeline, then composes a `ResourcePool` **of the same name** whose
inventory is the discovered identifiers. `ResourceRequest`s target that pool
exactly as above — they don't know the inventory was discovered. The source sets the
pool's `inventory` and overwrites edits to it.

```
AWSResourcePoolSource  ──function-aws-query──▶  status.discovered = [{identifier, properties}, …]
        │                                                    │
        │  composes (ownerRef)                               │ extract itemField + protect-grants drift
        ▼                                                    ▼
ResourcePool (same name)  ◀── spec.inventory = [vpc-…, vpc-…] ──┘
                              spec.withheld  = the drifted ones
        ▲
        │  poolRef
ResourceRequest  ──▶  Granted
```

### AWS credentials

The query reads its credentials from the Secret `aws-creds` in the namespace
`crossplane-system`: the key `credentials` holds an AWS credentials file whose
`[default]` profile has static keys. The composition supports no other identity, so
all sources of a control plane share this one. Without the Secret a source is
`Synced=False` and does nothing: a new source composes no pool, and an existing pool
stays as it is.

```bash
kubectl create secret generic aws-creds -n crossplane-system \
  --from-file=credentials="$HOME/.aws/credentials"
```

This copies the whole file, with every profile in it. The query goes through the AWS
Cloud Control API. The keys need `cloudformation:ListResources` and the permissions to
read the resource type, e.g. `ec2:DescribeVpcs`, and unless `hydrate` is `"false"` also
`cloudformation:GetResource`.

### Example

All VPCs of a region, by their IDs:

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
    hydrate: "false"            # little more than the identifiers: fastest, least IAM
  # itemField: identifier       # the default
```

### Filters and properties need `hydrate: "true"`

With `hydrate: "false"`, AWS returns little more than the identifiers. That is enough
for a pool of all resources of a type, but tags and most properties are missing: a
filter then matches nothing, an `itemField` such as `properties.CidrBlock` finds
nothing, and the pool is empty but for items that are granted already, without an
error. `hydrate: "true"`, which is also what a missing `hydrate` means, reads every
resource in full, with one more call to AWS for each.

A pool with the CIDR blocks of the VPCs that have the tag `pool=shared`:

```yaml
apiVersion: example.upbound.io/v1alpha1
kind: AWSResourcePoolSource
metadata:
  name: shared-cidrs
  namespace: default
spec:
  region: us-west-1
  parameters:
    typeName: "AWS::EC2::VPC"
    hydrate: "true"             # needed by filters and by itemField below
  filters:
  - name: "tag:pool"            # or a property, e.g. CidrBlock
    values: ["shared"]
  itemField: properties.CidrBlock
```

The full result is in `status.discovered`. With `hydrate: "true"` that is every
property of every resource that matches the filters, so many resources make a large
object, and etcd refuses one over about 1.5 MB. Use filters, or `hydrate: "false"`
where the identifiers are enough.

The extractor (`compose-poolsource`) is **provider-agnostic** — it works in opaque
strings via a configurable `itemField`, so an `AzureResourcePoolSource` (using
`function-azresourcegraph`) or a GCP equivalent reuses it unchanged; only the
query function and its spec differ.

### Drift policy: ProtectGrants

If a discovered item later vanishes from the query while it is still **granted**,
the source keeps it in inventory (so the live grant never flaps) and flags it via
`status.drifted` and a `Drifted` condition. The request that has the item keeps it,
and no other request gets it: the source lists it in the pool's `spec.withheld`. Once
the holding request is deleted, the orphan drops out on the next reconcile, also when
other requests wait for an item. If the query returns the item again, it is an
ordinary item again.

An item counts as drifted from the first query that doesn't return it. Until then the
pool doesn't know that it is gone, and may still grant it.

This protects a grant from a change in AWS, not from deleting the source: that
deletes the pool with all its grants.

### AWSResourcePoolSource API

| Field | Description |
|-------|-------------|
| `spec.region` | AWS region to query (**required**). |
| `spec.parameters` | Query parameters for `function-aws-query`, all strings: `typeName` (the query fails without it), `hydrate`, `resourceModel`, `roleArn`. |
| `spec.filters` | Optional filters (`{name, values}`) on tags (`tag:<key>`) and top-level properties. A resource must match all of them. They need `hydrate: "true"`. |
| `spec.itemField` | Dot-path extracted per result to form an item. Default `identifier`. Most `properties.…` paths need `hydrate: "true"`. |
| `spec.driftPolicy` | `ProtectGrants` (default; only supported value in v1alpha1). |
| `status.discovered` | Result of the last successful query, `[{identifier, properties}, …]`. Large with `hydrate: "true"` and many resources. |
| `status.inventoryCount` / `poolRef` | Item count fed to the pool / composed pool name. |
| `status.drifted` | Granted items no longer returned by the query: retained for their requests, and granted to no other. |
| condition `Drifted` | `True` (`OrphanedGrants`) when `status.drifted` is non-empty, else `False`. |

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

There is no release yet, and the package's repository,
`xpkg.upbound.io/solutions/pool`, can't be read without a login. Until there is a
release, run the package from source on a local control plane, a kind cluster that `up`
creates with Docker:

```bash
up project run --local      # builds the package and installs it; kubectl context kind-up-pool
up project stop             # deletes the control plane
```

The package is for Crossplane v2. It needs no provider: it depends only on
`function-auto-ready` and `function-aws-query`, which are installed with it.

## Testing

The functions, their unit tests and the package's tests are written in Go. Build
first: `up project build` also generates the Go models that they import.

```bash
up project build

# unit tests of the functions
(cd functions/compose-resourcepool && go test ./...)
(cd functions/compose-resourcerequest && go test ./...)
(cd functions/compose-poolsource && go test ./...)

# composition (render) tests; they need Docker, but no cluster and no AWS
up test run tests/*
```

The end-to-end test, [`tests/e2etest-resourcerequest`](tests/e2etest-resourcerequest/),
applies a pool and two requests to a control plane that `up` creates for it, and waits
until both requests are granted. It needs an Upbound login and creates nothing in a
cloud account. It doesn't cover `AWSResourcePoolSource`, which needs AWS keys.

```bash
up test run tests/* --e2e
```

The acid tests are scripts that run edge cases against a control plane with the
package, in the kubectl context `kind-up-pool`:

```bash
tests/acid-test-pool.sh      # the pool kernel (30 scenarios)
tests/acid-test-source.sh    # AWSResourcePoolSource, reads live AWS
tests/acid-test-consumer.sh  # examples/consumer, creates a security group in live AWS
```

The last two use the AWS CLI and the static keys of the profile `$AWS_PROFILE` (or
`default`) in `~/.aws/credentials`, in the region `us-west-1`:

- `acid-test-source.sh` needs two VPCs there, and `python3`. It overwrites the Secret
  `aws-creds` in `crossplane-system` with your keys.
- `acid-test-consumer.sh` needs one VPC there, and
  [`examples/consumer`](examples/consumer/) installed on the same control plane. It
  creates a security group in that VPC and deletes it again.

> Composition tests don't apply anything to an API server, so they don't show whether
> it accepts a status. A pool whose last grant is released is such a case; the acid test
> of the pool covers it.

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
