"""ResourceRequest composition function.

A ResourceRequest is an inert ask. It declares which pool it targets via a
``poolRef`` label (the single source of truth — the same label the pool selects
on). This function reads that label, dynamically fetches the one referenced
ResourcePool by name, reads this request's own grant from the pool's status
ledger, and surfaces it as status.granted / status.phase plus a cert-manager-
style ``Granted`` condition. It composes no managed resources.
"""

from crossplane.function import request, resource, response
from crossplane.function.proto.v1 import run_function_pb2 as fnv1

API_VERSION = "example.upbound.io/v1alpha1"


def _set_condition(rsp, typ: str, ok: bool, reason: str, message: str) -> None:
    """Append a status condition targeting the composite (XR).

    Never set the reserved ``Ready`` condition — Crossplane owns it. The
    ``Granted`` condition is the authoritative domain signal.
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


def resolve(pools: list, pool_name: str, ns: str, request_key: str):
    """Resolve this request's grant from the fetched pool(s). Pure.

    Returns (pool_found: bool, granted_item: str | None).
    """
    pool = next(
        (
            p
            for p in (pools or [])
            if p.get("metadata", {}).get("name") == pool_name
            and p.get("metadata", {}).get("namespace") == ns
        ),
        None,
    )
    if pool is None:
        return False, None
    allocations = (pool.get("status", {}) or {}).get("allocations", {}) or {}
    return True, allocations.get(request_key)


def compose(req: fnv1.RunFunctionRequest, rsp: fnv1.RunFunctionResponse):
    xr = resource.struct_to_dict(req.observed.composite.resource)
    meta = xr.get("metadata", {})
    ns = meta.get("namespace", "")
    name = meta.get("name", "")
    request_key = f"{ns}/{name}"
    pool_name = (meta.get("labels") or {}).get("poolRef", "")

    if not pool_name:
        rsp.desired.composite.resource.update({"status": {"phase": "Pending"}})
        _set_condition(
            rsp,
            "Granted",
            False,
            "NoPoolRef",
            "request has no 'poolRef' label naming a ResourcePool",
        )
        response.normal(rsp, "missing poolRef label")
        return

    # Dynamically fetch the single referenced pool by name. Issued every
    # invocation (idempotent); Crossplane fetches it and re-invokes until the
    # requirements stabilize, so `pools` is populated on the settled call.
    response.require_resources(
        rsp,
        "pool",
        API_VERSION,
        "ResourcePool",
        match_name=pool_name,
        namespace=ns,
    )
    pools = request.get_required_resources(req, "pool")
    found, item = resolve(pools, pool_name, ns, request_key)

    if not found:
        rsp.desired.composite.resource.update({"status": {"phase": "Pending"}})
        _set_condition(
            rsp,
            "Granted",
            False,
            "PoolNotFound",
            f"pool {pool_name!r} not found in namespace {ns!r}",
        )
        response.normal(rsp, f"pool {pool_name!r} not found")
        return

    if item:
        rsp.desired.composite.resource.update(
            {"status": {"granted": item, "phase": "Granted"}}
        )
        _set_condition(
            rsp,
            "Granted",
            True,
            "Allocated",
            f"granted {item} from pool {pool_name}",
        )
        response.normal(rsp, f"granted {item}")
    else:
        rsp.desired.composite.resource.update({"status": {"phase": "Pending"}})
        _set_condition(
            rsp,
            "Granted",
            False,
            "Pending",
            f"no capacity in pool {pool_name}",
        )
        response.normal(rsp, f"pending in pool {pool_name}")
