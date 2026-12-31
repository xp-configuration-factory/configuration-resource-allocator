"""AWSResourcePoolSource composition function (the discovery extractor).

Provider-agnostic glue for the discovery layer. A prior pipeline step
(function-aws-query for AWS; function-azresourcegraph for Azure; etc.) writes its
raw query result to the composite's ``status.discovered``. This function extracts
an inventory item from each entry (via ``spec.itemField``), applies the
ProtectGrants drift policy against the composed pool's current grants, and
composes a ResourcePool child of the same name whose ``spec.inventory`` is the
result. ResourceRequests then target that pool exactly as if it were hand-curated.

The extraction + drift logic lives in ``build_inventory`` as a pure function (no
SDK imports) so it can be unit-tested directly. ``compose`` is thin glue.
"""

from crossplane.function import resource, response
from crossplane.function.proto.v1 import run_function_pb2 as fnv1

# GVK of the kernel pool this source composes.
POOL_API_VERSION = "example.upbound.io/v1alpha1"
POOL_KIND = "ResourcePool"
# Internal composition-resource name for the composed pool (the key in
# rsp.desired.resources / req.observed.resources). Not the Kubernetes name.
POOL_RESOURCE_NAME = "pool"


def _set_condition(rsp, typ: str, ok: bool, reason: str, message: str) -> None:
    """Append a status condition targeting the composite (XR).

    v0.9.0 has no response.set_conditions helper, so we write the proto field
    directly. Never set the reserved ``Ready`` condition — Crossplane owns it.
    """
    c = rsp.conditions.add()
    c.type = typ
    c.status = (
        fnv1.Status.STATUS_CONDITION_TRUE
        if ok
        else fnv1.Status.STATUS_CONDITION_FALSE
    )
    c.reason = reason
    c.message = message
    c.target = fnv1.Target.TARGET_COMPOSITE


def _dig(entry: dict, path: str):
    """Resolve a dot-path (e.g. 'identifier' or 'properties.CidrBlock') from a
    discovered entry. Returns None if any segment is missing or not a mapping."""
    cur = entry
    for part in path.split("."):
        if not isinstance(cur, dict) or part not in cur:
            return None
        cur = cur[part]
    return cur


def build_inventory(
    discovered: list,
    item_field: str,
    child_allocations: dict,
) -> tuple:
    """Compute the pool inventory from a query result. Pure and deterministic.

    Args:
        discovered: Raw query entries (e.g. [{identifier, properties}, ...]).
        item_field: Dot-path extracted from each entry to form an item.
        child_allocations: The composed pool's current status.allocations
            ({request_key: item}); empty on the first reconcile.

    Returns:
        (inventory, drifted) where ``inventory`` is the deduped discovered items
        plus any still-granted items missing from the query (ProtectGrants), and
        ``drifted`` is that set of protected orphans.
    """
    # 1. Extract + dedupe discovered items, preserving first-seen order.
    seen = set()
    ids = []
    for entry in discovered or []:
        if not isinstance(entry, dict):
            continue
        item = _dig(entry, item_field or "identifier")
        if not isinstance(item, str) or item == "":
            continue
        if item not in seen:
            seen.add(item)
            ids.append(item)

    # 2. ProtectGrants: any item still granted but no longer discovered is an
    #    orphan — keep it in inventory so the live grant doesn't get reclaimed,
    #    and surface it as drift.
    granted = list((child_allocations or {}).values())
    orphans = []
    orphan_seen = set()
    for g in granted:
        if g not in seen and g not in orphan_seen:
            orphan_seen.add(g)
            orphans.append(g)

    return ids + orphans, orphans


def compose(req: fnv1.RunFunctionRequest, rsp: fnv1.RunFunctionResponse):
    # Spec comes from the real (observed) XR; the discovered result was written
    # to the *desired* composite status by the prior function-aws-query step.
    xr_obs = resource.struct_to_dict(req.observed.composite.resource)
    meta = xr_obs.get("metadata", {})
    name = meta.get("name", "")
    ns = meta.get("namespace", "")
    spec = xr_obs.get("spec", {}) or {}
    item_field = spec.get("itemField") or "identifier"

    xr_des = resource.struct_to_dict(req.desired.composite.resource)
    discovered = (xr_des.get("status", {}) or {}).get("discovered", []) or []

    # The composed pool's live grants — observed automatically (it is our child).
    # Absent on the first reconcile (pool not created yet) → no grants to protect.
    child_allocations = {}
    if POOL_RESOURCE_NAME in req.observed.resources:
        child = resource.struct_to_dict(
            req.observed.resources[POOL_RESOURCE_NAME].resource
        )
        child_allocations = (child.get("status", {}) or {}).get("allocations") or {}

    inventory, drifted = build_inventory(discovered, item_field, child_allocations)

    # Compose the ResourcePool child (same name + namespace as this source).
    rsp.desired.resources[POOL_RESOURCE_NAME].resource.update(
        {
            "apiVersion": POOL_API_VERSION,
            "kind": POOL_KIND,
            "metadata": {"name": name, "namespace": ns},
            "spec": {"inventory": inventory},
        }
    )

    # Add to the status that the query's step wrote. Updating "status" on the
    # resource itself would replace it as a whole, status.discovered included.
    rsp.desired.composite.resource.get_or_create_struct("status").update(
        {
            "inventoryCount": len(inventory),
            "drifted": drifted,
            "poolRef": name,
        }
    )

    if drifted:
        _set_condition(
            rsp,
            "Drifted",
            True,
            "OrphanedGrants",
            f"{len(drifted)} granted item(s) no longer returned by the query, "
            f"retained in inventory: {drifted}",
        )
    else:
        _set_condition(
            rsp,
            "Drifted",
            False,
            "InSync",
            f"{len(inventory)} item(s) discovered; inventory matches the query",
        )

    response.normal(
        rsp,
        f"discovered {len(inventory)} item(s), {len(drifted)} drifted",
    )
