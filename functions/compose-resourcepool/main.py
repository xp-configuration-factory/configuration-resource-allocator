"""ResourcePool composition function.

Fetches every ResourceRequest in the pool's namespace (via the pipeline's
requiredResources), filters those that target this pool, and computes a
deterministic, sticky allocation of inventory items to requests. The resulting
grant ledger is written to the pool's status, where ResourceRequests read their
own grant.

The allocation logic lives in ``allocate`` as a pure function (no SDK imports)
so it can be unit-tested directly. ``compose`` is thin glue around it.
"""

from crossplane.function import request, resource, response
from crossplane.function.proto.v1 import run_function_pb2 as fnv1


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


def _request_key(req_dict: dict) -> str:
    """Stable ledger key for a request: '<namespace>/<name>'."""
    meta = req_dict.get("metadata", {})
    return f"{meta.get('namespace', '')}/{meta.get('name', '')}"


def _sort_key(req_dict: dict):
    """FIFO ordering: oldest first, name as a deterministic tie-breaker.

    A missing creationTimestamp sorts last (treated as "just created").
    """
    meta = req_dict.get("metadata", {})
    return (meta.get("creationTimestamp") or "~", meta.get("name", ""))


def allocate(
    inventory: list,
    prior: dict,
    requests: list,
    pool_ns: str,
    pool_name: str,
) -> dict:
    """Compute the grant ledger for a pool. Pure and deterministic.

    Args:
        inventory: Pool spec.inventory (list of item id strings; may contain dupes).
        prior: Observed pool status.allocations ({request_key: item}).
        requests: Fetched ResourceRequest dicts. The pool's poolRef label is the
            single source of truth for which pool a request targets.
        pool_ns: This pool's namespace.
        pool_name: This pool's name.

    Returns:
        A dict shaped like the pool's status: allocations, available, total,
        used, availableCount, pending.
    """
    # 1. Dedupe inventory, preserving first-seen order.
    seen = set()
    unique_inventory = []
    for item in inventory or []:
        if item not in seen:
            seen.add(item)
            unique_inventory.append(item)
    inventory_set = set(unique_inventory)

    # 2. Requests that belong to this pool (same namespace + poolRef label).
    #    The dynamic match_labels selector already scopes the fetch to this
    #    pool; this re-check is defensive and keeps the function self-contained.
    mine = [
        r
        for r in (requests or [])
        if r.get("metadata", {}).get("namespace") == pool_ns
        and (r.get("metadata", {}).get("labels") or {}).get("poolRef") == pool_name
    ]
    live_keys = {_request_key(r) for r in mine}

    # 3. Retain prior grants whose request still exists and whose item is still
    #    in inventory (stickiness — surviving requests keep their item). Guard
    #    against a stale status double-granting an item.
    allocations = {}
    taken = set()
    for key, item in (prior or {}).items():
        if key in live_keys and item in inventory_set and item not in taken:
            allocations[key] = item
            taken.add(item)

    # 4. Available = inventory minus retained, in inventory order.
    available = [item for item in unique_inventory if item not in taken]

    # 5. Ungranted live requests, FIFO. This is where reclaim + auto-promotion
    #    happen: freed items are in `available`, and the oldest pending request
    #    takes the next one.
    ungranted = sorted(
        (r for r in mine if _request_key(r) not in allocations),
        key=_sort_key,
    )

    # 6. Fill.
    for r in ungranted:
        if not available:
            break
        allocations[_request_key(r)] = available.pop(0)

    pending = sum(1 for r in mine if _request_key(r) not in allocations)

    return {
        "allocations": allocations,
        "available": available,
        "total": len(unique_inventory),
        "used": len(allocations),
        "availableCount": len(available),
        "pending": pending,
    }


def compose(req: fnv1.RunFunctionRequest, rsp: fnv1.RunFunctionResponse):
    xr = resource.struct_to_dict(req.observed.composite.resource)
    meta = xr.get("metadata", {})
    pool_ns = meta.get("namespace", "")
    pool_name = meta.get("name", "")

    inventory = xr.get("spec", {}).get("inventory", []) or []
    prior = (xr.get("status", {}) or {}).get("allocations", {}) or {}

    # Dynamically select this pool's requests by the poolRef label. Issued every
    # invocation (idempotent); Crossplane fetches them and re-invokes until the
    # requirements stabilize, so `requests` is populated on the settled call.
    if pool_name:
        response.require_resources(
            rsp,
            "requests",
            "example.upbound.io/v1alpha1",
            "ResourceRequest",
            match_labels={"poolRef": pool_name},
            namespace=pool_ns,
        )
    requests = request.get_required_resources(req, "requests")

    status = allocate(inventory, prior, requests, pool_ns, pool_name)

    rsp.desired.composite.resource.update({"status": status})

    if status["pending"] > 0:
        _set_condition(
            rsp,
            "Exhausted",
            True,
            "NoCapacity",
            f"{status['pending']} request(s) pending; "
            f"{status['availableCount']} item(s) available of {status['total']}",
        )
    else:
        _set_condition(
            rsp,
            "Exhausted",
            False,
            "CapacityAvailable",
            f"{status['used']} granted, "
            f"{status['availableCount']} available of {status['total']}",
        )

    response.normal(
        rsp,
        f"granted {status['used']}, available {status['availableCount']}, "
        f"pending {status['pending']}",
    )
