# ResourcePoolSource — Design (provider-agnostic discovery layer)

A discovery layer that feeds **live cloud resource IDs** into the
provider-agnostic allocation kernel (`ResourcePool` / `ResourceRequest`). A
provider-specific Source XR queries the cloud (read-only) and **composes a
generic `ResourcePool`** whose `inventory` is the set of discovered identifiers.
Requests target that `ResourcePool` exactly as before. The kernel knows nothing of
clouds or drift: the source tells it which items there are, and which of them not to
grant any more.

First implementation: **`AWSResourcePoolSource`**, backed by Yury Tsarev's
[`function-aws-query`](https://github.com/upbound/function-aws-query)
(`xpkg.upbound.io/upbound/function-aws-query`). Azure (`function-azresourcegraph`)
and GCP follow the same shape.

## Topology (locked)

```
┌─ provider-specific (discovery) ─────────────────────────┐   ┌─ provider-agnostic kernel ─┐
  AWSResourcePoolSource/account-vpcs                            ResourcePool + ResourceRequest
    [function-aws-query] ─▶ status.discovered                   (opaque strings; allocate())
    [compose-poolsource] ─── composes ──▶ ResourcePool/account-vpcs
                                              ▲    spec.inventory: [vpc-…, …]
                                              │    spec.withheld:  [the drifted ones]
                                              └── reads child status.allocations (drift)
└──────────────────────────────────────────────────────────┘   └────────────────────────────┘
                                  the contract = lists of opaque strings
```

- **Generic kernel + provider Sources.** The Source *composes* a `ResourcePool`
  as a child XR (nested composition). Requests always target `ResourcePool` —
  one kind, forever. A new provider is purely additive; the kernel, the
  extractor's drift logic, and the request side never change.
- **Pool name = source name** (same namespace). `AWSResourcePoolSource/account-vpcs`
  → `ResourcePool/account-vpcs`; requests use `poolRef: account-vpcs`. 1:1 mental
  model — the source *is* the pool's identity.

## Empirically verified (2026-06-17, live)

All facts below were verified live, not from docs:

| # | Fact | Evidence |
|---|------|----------|
| 1 | `function-aws-query` output = `[{identifier, properties{…}}]`, lowercase keys, `properties` a parsed map | live render, `ListResources AWS::EC2::VPC` vs acct 609897127049 |
| 2 | `hydrate:"false"` → `identifier` + minimal `{VpcId}`; `"true"` → full model (CidrBlock, Tags, …) | both rendered |
| 3 | Credentials = **step-level `credentials:`** Secret (AWS shared-creds INI, byte-identical to provider-upjet-aws); `input.identity` optional, defaults to Secret | render used a Secret built from `~/.aws/credentials` |
| 4 | **Nested XR**: a v2 namespaced XR composes another namespaced XR with a chosen name; the child runs its own composition; parent observes child `status`; `ownerReference` gives cascade delete | live on `kind-up-pool`: `XPoolProbe/p1` → `ResourcePool/p1-pool`, parent read `childTotal:3` from child status, child deleted on parent delete |
| 5 | `regionRef`/`parametersRef`/`filtersRef` resolve from the XR's own `spec.` paths | spec-driven render returned VPC IDs |
| 6 | Package pullable | `xpkg.upbound.io/upbound/function-aws-query:v0.1.0` (also `v0.2.0-rc1`) |

Two refinements surfaced:
- **The child isn't among the observed resources on the first reconcile** (not created
  yet), so the extractor must handle a missing child and a missing child status.
  Semantically fine: a not-yet-created pool has no grants to protect.
- **Credentials are static in the Composition**, not patchable from the XR spec
  (Crossplane resolves function credentials before the function runs). This fits
  the single-account premise: one composition, one creds Secret, many Sources.
  The *query* (region/params/filters) is per-instance via `*Ref`; the *creds* are
  per-composition.

## Locked decisions

| Decision | Choice |
|----------|--------|
| Topology / naming | Generic kernel + Source composes a `ResourcePool` named **same as the source** |
| Drift policy | **Protect grants** — never remove an in-use item; raise a `Drifted` condition |
| Extractor | **Go** embedded function (`compose-poolsource`), unit-testable like `allocate` |
| AWS first cut | **Generic `parameters.typeName`** passthrough (VPC/Subnet/SG/any). `hydrate:"false"` is enough for a pool of identifiers (fastest, least IAM); filters and most properties need `hydrate:"true"`, which is also what a missing `hydrate` means |
| Item value | `spec.itemField`, default **`identifier`**; e.g. `properties.CidrBlock` for CIDR pools (needs `hydrate:"true"`) |

### Drift policy: Protect grants

```
discovered  = ids from status.discovered (via itemField)
granted     = values of child ResourcePool.status.allocations   (none on first reconcile)
orphans     = granted − discovered          # granted-but-vanished-from-cloud
inventory   = discovered ∪ orphans          # union, discovered order then orphans
withheld    = orphans                        # the pool doesn't grant them anew
drifted     = orphans                        # surfaced for the admin
```

- Grants never flap because an item vanished from the cloud.
- `Drifted=True` (reason `OrphanedGrants`, message lists the orphans) when
  `orphans` is non-empty; the items linger in inventory until their request is
  deleted, then drop out on the next reconcile.
- A drifted item is never granted anew. When its request is deleted, the pool frees the
  item before the source can take it out of the inventory; `spec.withheld` is what keeps
  the pool from giving it to a request that waits. The source sets that field only while
  there are orphans.
- An item counts as drifted from the first query that doesn't return it. Until then the
  pool may still grant it.
- The policy covers a change in the cloud only. Deleting the source deletes the pool,
  and every request loses its item.

## API: AWSResourcePoolSource

```yaml
apiVersion: example.upbound.io/v1alpha1   # same group as the kernel
kind: AWSResourcePoolSource
metadata: { name: account-vpcs, namespace: platform }
spec:
  region: us-west-1                # → regionRef: spec.region
  parameters:                      # → parametersRef: spec.parameters (string map, passthrough)
    typeName: AWS::EC2::VPC
    hydrate: "true"                # filters and most properties need it; "false" is enough for IDs
  filters:                         # optional → filtersRef: spec.filters
  - name: "tag:pool"
    values: ["shared"]
  itemField: identifier            # default; or properties.CidrBlock, etc.
status:
  discovered:                      # written by function-aws-query (target: status.discovered)
  - { identifier: vpc-…, properties: { … } }
  inventoryCount: 8
  drifted: []                      # orphaned-but-granted items (protect policy)
  poolRef: account-vpcs            # the composed ResourcePool's name
  # condition: Drifted (OrphanedGrants | InSync)
```

`status.discovered` keeps the full result. With `hydrate: "true"` that is every
property of every resource that matches the filters, so many resources make a large
object, and etcd refuses one over about 1.5 MB.

> `region`/`parameters`/`filters` drive the query per-instance via `*Ref`.
> AWS credentials are **not** in the spec — they're a static `credentials:` Secret
> on the composition step (single-account model). Without that Secret, or when the query
> fails, the source is `Synced=False` and changes nothing: an existing pool stays as it
> is, and a new source composes none.

## Composition: AWSResourcePoolSource

```yaml
spec:
  mode: Pipeline
  compositeTypeRef: { apiVersion: example.upbound.io/v1alpha1, kind: AWSResourcePoolSource }
  pipeline:
  - step: query-aws                 # function-aws-query → status.discovered
    functionRef: { name: upbound-function-aws-query }
    input:
      apiVersion: aws.fn.crossplane.io/v1beta1
      kind: Input
      queryType: ListResources
      regionRef: spec.region
      parametersRef: spec.parameters
      filtersRef: spec.filters       # harmless if absent
      target: status.discovered
      skipQueryWhenTargetHasData: false
    credentials:
    - name: aws-creds
      source: Secret
      secretRef: { namespace: crossplane-system, name: aws-creds }
  - step: compose-poolsource         # extract + drift + compose ResourcePool
    functionRef: { name: solutions-poolcompose-poolsource }
  - step: crossplane-contrib-function-auto-ready
    functionRef: { name: crossplane-contrib-function-auto-ready }
```

> **Confirmed live:** `compose-poolsource` reads `status.discovered` from the *desired*
> composite resource of its request — the prior step's write is threaded through the
> pipeline's desired state, while the observed status may still have the last result.
> Verified end-to-end on `kind-up-pool`: a source discovered 8 VPCs and the extractor
> composed a pool with exactly those IDs. (Fallback if ever needed:
> `target: context.discovered` + read the pipeline's context.)
> The dependency function's installed ref name is **`upbound-function-aws-query`**
> (confirmed via `kubectl get functions`).

## Extractor function: `compose-poolsource`

Pure logic + thin glue, mirroring `compose-resourcepool`. The logic is
`buildInventory` in `functions/compose-poolsource/inventory.go`:

```
input:
  name, namespace   of the source
  itemField         spec.itemField, or identifier
  discovered        status.discovered of the desired source, from the query step
  granted           status.allocations of the observed child pool, {request key: item};
                    none before the child exists

1. items   = the value at itemField of each entry of discovered, in its order, each once;
             an entry without a non-empty string there is left out
2. drifted = the granted items that aren't in items, in the order of the request keys
3. compose the ResourcePool, composition resource name "pool", with the name and the
   namespace of the source, spec.inventory = items + drifted and, if drifted isn't
   empty, spec.withheld = drifted
4. write the status:
   inventoryCount = number of items in the inventory
   drifted
   poolRef        = name
   condition Drifted: True (OrphanedGrants, the message lists the items) if drifted
   isn't empty, else False (InSync)
```

The composition resource name `pool` must stay as it is: under another name Crossplane
would delete the pool and make a new one, without the record of the grants.

The unit tests cover empty discovery, duplicates, `identifier` and a property path as
`itemField`, unusable entries, a granted item that is retained and reported, one that
leaves once its grant is gone, and a child that doesn't exist yet. Run them with
`go test ./...` in `functions/compose-poolsource/`, after `up project build`.

## Generic extension (Azure / GCP)

Adding a provider is additive — kernel, extractor drift logic, and request side
unchanged:

1. New XRD `<Provider>ResourcePoolSource` with that provider's query-knob spec.
2. New composition: `[<provider>-query-fn → status.discovered]` + the **shared
   `compose-poolsource`** + `auto-ready`.
3. Convention: every provider's query step targets the **same** field
   (`status.discovered`); the extractor always reads it and applies `itemField`.

| Provider | Query fn | `status.discovered` entry | `itemField` default |
|----------|----------|---------------------------|---------------------|
| AWS `ListResources` | `function-aws-query` | `{identifier, properties{…}}` | `identifier` |
| AWS `GetResources` (tags) | `function-aws-query` | `{arn, tags{}}` | `arn` |
| Azure | `function-azresourcegraph` | `{id, name, …}` | `id` |
| GCP | (gcp query fn) | `{name, …}` | `name` |

Adding a new **AWS resource type** needs nothing but `spec.parameters.typeName` (and
`resourceModel`, for the types that AWS doesn't list without it).

## Open micro-decisions (defaults chosen)

1. **Refresh cadence** — default `skipQueryWhenTargetHasData: false` (continuous
   reconcile). Expose `spec.queryIntervalMinutes` → `queryIntervalMinutes` to
   throttle if AWS rate-limits.
2. **Discovered channel** — `status.discovered` (debuggable on the XR), read from the
   desired state. Fallback: `context.discovered`, which keeps a large result out of the
   XR.
3. **Region** — required `spec.region` for v1alpha1 (function can also fall back
   to the credential profile / `AWS_REGION`, but explicit is clearer).
4. **Credentials Secret** — fixed in the composition (`crossplane-system/aws-creds`),
   built from `~/.aws/credentials` for local runs.

## Implementation and tests

- `apis/awsresourcepoolsource/`: the XRD and the composition (`function-aws-query` →
  `compose-poolsource` → `function-auto-ready`).
- `functions/compose-poolsource/`: the extractor, in Go, with its unit tests.
- `tests/test-awsresourcepoolsource/`: composition tests that render the source with a
  given query result, without AWS (`up test run tests/*`).
- `tests/acid-test-source.sh`: end-to-end against a live control plane and live AWS; the
  [functionality report](functionality-report.md) has its results. The end-to-end test in
  `tests/e2etest-resourcerequest/` doesn't cover the source, because the query needs AWS
  keys.
