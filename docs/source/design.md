# ResourcePoolSource — Design (provider-agnostic discovery layer)

A discovery layer that feeds **live cloud resource IDs** into the
provider-agnostic allocation kernel (`ResourcePool` / `ResourceRequest`). A
provider-specific Source XR queries the cloud (read-only) and **composes a
generic `ResourcePool`** whose `inventory` is the set of discovered identifiers.
Requests target that `ResourcePool` exactly as before — the kernel is untouched.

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
                                              └── reads child status.allocations (drift)
└──────────────────────────────────────────────────────────┘   └────────────────────────────┘
                                  the contract = "a list of opaque strings"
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
- **`.observed.resources` is nil on the first reconcile** (child not created yet),
  so the extractor must nil-guard the child-status read. Semantically fine: a
  not-yet-created pool has no grants to protect.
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
| Extractor | **Python** embedded function (`compose-poolsource`), unit-testable like `allocate()` |
| AWS first cut | **Generic `parameters.typeName`** passthrough (VPC/Subnet/SG/any), default **`hydrate:"false"`** (IDs only — fastest, least IAM) |
| Item value | `spec.itemField`, default **`identifier`**; e.g. `properties.CidrBlock` for CIDR pools |

### Drift policy: Protect grants

```
discovered  = ids from status.discovered (via itemField)
granted     = values of child ResourcePool.status.allocations   (nil-guarded; {} on first reconcile)
orphans     = granted − discovered          # granted-but-vanished-from-cloud
inventory   = discovered ∪ orphans          # union, discovered order then orphans
drifted     = orphans                        # surfaced for the admin
```

- Grants never flap because an item vanished from the cloud.
- `Drifted=True` (reason `OrphanedGrants`, message lists the orphans) when
  `orphans` is non-empty; the items linger in inventory until their request is
  deleted, then drop out naturally on the next reconcile.

## API: AWSResourcePoolSource

```yaml
apiVersion: example.upbound.io/v1alpha1   # same group as the kernel
kind: AWSResourcePoolSource
metadata: { name: account-vpcs, namespace: platform }
spec:
  region: us-west-1                # → regionRef: spec.region
  parameters:                      # → parametersRef: spec.parameters (string map, passthrough)
    typeName: AWS::EC2::VPC
    hydrate: "false"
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
  # conditions: Discovered (query ok + count), Drifted (orphaned grants)
```

> `region`/`parameters`/`filters` drive the query per-instance via `*Ref`.
> AWS credentials are **not** in the spec — they're a static `credentials:` Secret
> on the composition step (single-account model).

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
  - step: compose-poolsource         # python: extract + drift + compose ResourcePool
    functionRef: { name: solutions-poolcompose-poolsource }
  - step: ready
    functionRef: { name: crossplane-contrib-function-auto-ready }
```

> **Build-time check (✅ confirmed live):** `compose-poolsource` reads
> `status.discovered` from `req.desired` — the prior step's write is threaded
> through the pipeline's *desired* state. Verified end-to-end on `kind-up-pool`:
> a source discovered 8 VPCs and the extractor composed a pool with exactly those
> IDs. (Fallback if ever needed: `target: context.discovered` + read `req.context`.)
> The dependency function's installed ref name is **`upbound-function-aws-query`**
> (confirmed via `kubectl get functions`).

## Extractor function: `compose-poolsource`

Pure logic + thin glue, mirroring `compose-resourcepool`:

```python
def build_inventory(discovered, item_field, child_allocations):
    """Pure. Returns (inventory, drifted)."""
    ids = [ dig(e, item_field) for e in (discovered or []) ]   # default item_field="identifier"
    ids = dedupe(ids)
    granted = list((child_allocations or {}).values())
    orphans = [g for g in granted if g not in set(ids)]        # protect-grants
    return ids + orphans, orphans

def compose(req, rsp):
    self      = struct_to_dict(req.desired.composite.resource)  # discovered is in DESIRED
    spec      = self.get("spec", {})
    discovered = self.get("status", {}).get("discovered", [])
    name, ns  = observed.metadata.name, observed.metadata.namespace

    child = get_observed_resource(req, "pool")                  # nil on first reconcile
    child_allocations = (child or {}).get("status", {}).get("allocations") or {}

    inventory, drifted = build_inventory(
        discovered, spec.get("itemField", "identifier"), child_allocations)

    # compose the ResourcePool child (same name/namespace as the source)
    rsp.desired.resources["pool"].resource.update({
        "apiVersion": "example.upbound.io/v1alpha1",
        "kind": "ResourcePool",
        "metadata": {"name": name, "namespace": ns},
        "spec": {"inventory": inventory},
    })

    # source status + Drifted condition
    set_status(self, inventoryCount=len(inventory), drifted=drifted, poolRef=name)
    if drifted:
        set_condition(rsp, "Drifted", True, "OrphanedGrants",
                      f"{len(drifted)} granted item(s) no longer in cloud: {drifted}")
    else:
        set_condition(rsp, "Drifted", False, "InSync",
                      f"{len(inventory)} item(s) discovered")
```

Unit tests (the correctness gate): empty discovery, dedupe, `itemField=identifier`
vs a property path, protect-grants union (orphan retained + reported), orphan
drops out once its grant disappears, nil child on first reconcile.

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

Adding a new **AWS resource type** needs nothing but `spec.parameters.typeName`.

## Open micro-decisions (defaults chosen)

1. **Refresh cadence** — default `skipQueryWhenTargetHasData: false` (continuous
   reconcile). Expose `spec.queryIntervalMinutes` → `queryIntervalMinutes` to
   throttle if AWS rate-limits.
2. **Discovered channel** — `status.discovered` (debuggable on the XR), read from
   `req.desired`. Fallback: `context.discovered`. Confirm at build.
3. **Region** — required `spec.region` for v1alpha1 (function can also fall back
   to the credential profile / `AWS_REGION`, but explicit is clearer).
4. **Credentials Secret** — fixed in the composition (`crossplane-system/aws-creds`),
   built from `~/.aws/credentials` for local runs.

## Build order (proposed)

1. `AWSResourcePoolSource` XRD (`apis/awsresourcepoolsource/definition.yaml`).
2. `compose-poolsource` python function + pure-logic unit tests (`build_inventory`).
3. Composition wiring (`function-aws-query` → extractor → auto-ready); add
   `function-aws-query` as a project dependency; create the `aws-creds` Secret.
4. `up project build`; render/test the extractor logic.
5. End-to-end on `kind-up-pool`: apply a Source → assert a `ResourcePool` appears
   with live VPC IDs → add `ResourceRequest`s → grants flow; then delete a VPC in
   AWS and confirm **protect-grants** keeps the in-use item + raises `Drifted`.
