from .model.io.upbound.dev.meta.compositiontest import v1alpha1 as compositiontest
from .model.io.k8s.apimachinery.pkg.apis.meta import v1 as k8s

API_VERSION = "example.upbound.io/v1alpha1"


def _pool(inventory, name="subnet-pool", namespace="team-a"):
    return {
        "apiVersion": API_VERSION,
        "kind": "ResourcePool",
        "metadata": {"name": name, "namespace": namespace},
        "spec": {"inventory": inventory},
    }


def _request(name, ts, pool="subnet-pool", namespace="team-a"):
    return {
        "apiVersion": API_VERSION,
        "kind": "ResourceRequest",
        "metadata": {
            "name": name,
            "namespace": namespace,
            "creationTimestamp": ts,
            "labels": {"poolRef": pool},
        },
        "spec": {},
    }


def _no_capacity(message):
    return {
        "type": "Exhausted",
        "status": "True",
        "reason": "NoCapacity",
        "message": message,
    }


def _capacity_available(message):
    return {
        "type": "Exhausted",
        "status": "False",
        "reason": "CapacityAvailable",
        "message": message,
    }


def _test(
    name,
    *,
    requests,
    allocations,
    available,
    total,
    used,
    availableCount,
    pending,
    exhausted,
    xr=None,
    xrPath=None,
    pool="subnet-pool",
    namespace="team-a",
    observedAllocations=None,
):
    """One render of a pool, with its whole status asserted.

    observedAllocations is the ledger of an earlier reconcile. The pool with that
    status goes into extraResources, where it replaces the XR as the function's
    input. In the XR itself the status would also be merged into the rendered
    one, and would hide a grant that the function drops.
    """
    extraResources = list(requests)
    if observedAllocations is not None:
        extraResources.append(
            {**xr, "status": {"allocations": observedAllocations}}
        )
    return compositiontest.CompositionTest(
        metadata=k8s.ObjectMeta(name=name),
        spec=compositiontest.Spec(
            compositionPath="apis/resourcepool/composition.yaml",
            xr=xr,
            xrPath=xrPath,
            xrdPath="apis/resourcepool/definition.yaml",
            timeoutSeconds=120,
            validate=False,
            extraResources=extraResources,
            assertResources=[
                {
                    "apiVersion": API_VERSION,
                    "kind": "ResourcePool",
                    "metadata": {"name": pool, "namespace": namespace},
                    "status": {
                        # Maps match as subsets: the number of keys is what
                        # makes a surplus grant or status field fail.
                        "(sort(keys(@)))": [
                            "allocations",
                            "available",
                            "availableCount",
                            "conditions",
                            "pending",
                            "total",
                            "used",
                        ],
                        "allocations": allocations,
                        "(length(keys(allocations)))": len(allocations),
                        "available": available,
                        "total": total,
                        "used": used,
                        "availableCount": availableCount,
                        "pending": pending,
                        "(conditions[?type == 'Exhausted'])": [exhausted],
                    },
                }
            ],
        ),
    )


# `up` finds the tests as module-level variables, one per test, not in a list.

# The example's pool holds [vpc-0a1b2c, vpc-0d3e4f]. Three requests want an item:
# the two oldest get one, in the order of the inventory.
test_exhaustion = _test(
    "test-resourcepool-exhaustion",
    xrPath="examples/resourcepool/example.yaml",
    pool="account-pool",
    namespace="default",
    requests=[
        _request("req-1", "2026-01-01T00:00:00Z", "account-pool", "default"),
        _request("req-2", "2026-01-01T00:00:01Z", "account-pool", "default"),
        _request("req-3", "2026-01-01T00:00:02Z", "account-pool", "default"),
    ],
    allocations={"default/req-1": "vpc-0a1b2c", "default/req-2": "vpc-0d3e4f"},
    available=[],
    total=2,
    used=2,
    availableCount=0,
    pending=1,
    exhausted=_no_capacity("1 request(s) pending; 0 item(s) available of 2"),
)

test_no_requests = _test(
    "test-resourcepool-no-requests",
    xrPath="examples/resourcepool/example.yaml",
    pool="account-pool",
    namespace="default",
    requests=[],
    allocations={},
    available=["vpc-0a1b2c", "vpc-0d3e4f"],
    total=2,
    used=0,
    availableCount=2,
    pending=0,
    exhausted=_capacity_available("0 granted, 2 available of 2"),
)

# Both items are granted already. The request that waits is older than the two
# that have them, and still gets nothing.
test_grant_stays = _test(
    "test-resourcepool-grant-stays",
    xr=_pool(["subnet-1", "subnet-2"]),
    observedAllocations={"team-a/newest": "subnet-1", "team-a/newer": "subnet-2"},
    requests=[
        _request("oldest", "2026-01-01T00:00:00Z"),
        _request("newer", "2026-01-01T00:00:01Z"),
        _request("newest", "2026-01-01T00:00:02Z"),
    ],
    allocations={"team-a/newest": "subnet-1", "team-a/newer": "subnet-2"},
    available=[],
    total=2,
    used=2,
    availableCount=0,
    pending=1,
    exhausted=_no_capacity("1 request(s) pending; 0 item(s) available of 2"),
)

# The request "deleted" had subnet-1. Its grant leaves the ledger, and the item
# goes to the oldest of the two that wait.
test_grant_reclaimed = _test(
    "test-resourcepool-grant-reclaimed",
    xr=_pool(["subnet-1", "subnet-2"]),
    observedAllocations={"team-a/deleted": "subnet-1", "team-a/holder": "subnet-2"},
    requests=[
        _request("waiting-second", "2026-01-01T00:00:02Z"),
        _request("waiting-first", "2026-01-01T00:00:01Z"),
        _request("holder", "2026-01-01T00:00:00Z"),
    ],
    allocations={"team-a/waiting-first": "subnet-1", "team-a/holder": "subnet-2"},
    available=[],
    total=2,
    used=2,
    availableCount=0,
    pending=1,
    exhausted=_no_capacity("1 request(s) pending; 0 item(s) available of 2"),
)

# subnet-0 was granted and has been taken out of the inventory since.
test_item_removed = _test(
    "test-resourcepool-item-removed",
    xr=_pool(["subnet-1", "subnet-2", "subnet-3"]),
    observedAllocations={"team-a/moved": "subnet-0", "team-a/holder": "subnet-1"},
    requests=[
        _request("moved", "2026-01-01T00:00:00Z"),
        _request("holder", "2026-01-01T00:00:01Z"),
    ],
    allocations={"team-a/moved": "subnet-2", "team-a/holder": "subnet-1"},
    available=["subnet-3"],
    total=3,
    used=2,
    availableCount=1,
    pending=0,
    exhausted=_capacity_available("2 granted, 1 available of 3"),
)

test_item_removed_none_free = _test(
    "test-resourcepool-item-removed-none-free",
    xr=_pool(["subnet-1"]),
    observedAllocations={"team-a/moved": "subnet-0", "team-a/holder": "subnet-1"},
    requests=[
        _request("moved", "2026-01-01T00:00:00Z"),
        _request("holder", "2026-01-01T00:00:01Z"),
    ],
    allocations={"team-a/holder": "subnet-1"},
    available=[],
    total=1,
    used=1,
    availableCount=0,
    pending=1,
    exhausted=_no_capacity("1 request(s) pending; 0 item(s) available of 1"),
)

# By name the order would be a, b, c.
test_oldest_first = _test(
    "test-resourcepool-oldest-first",
    xr=_pool(["subnet-1", "subnet-2"]),
    requests=[
        _request("a", "2026-01-01T00:00:02Z"),
        _request("b", "2026-01-01T00:00:01Z"),
        _request("c", "2026-01-01T00:00:00Z"),
    ],
    allocations={"team-a/c": "subnet-1", "team-a/b": "subnet-2"},
    available=[],
    total=2,
    used=2,
    availableCount=0,
    pending=1,
    exhausted=_no_capacity("1 request(s) pending; 0 item(s) available of 2"),
)

# The render hands the requests over sorted by name, whatever their order here. So
# this fails for another tie-breaker than the name, and not for a missing one.
test_same_age_by_name = _test(
    "test-resourcepool-same-age-by-name",
    xr=_pool(["subnet-1", "subnet-2"]),
    requests=[
        _request("c", "2026-01-01T00:00:00Z"),
        _request("b", "2026-01-01T00:00:00Z"),
        _request("a", "2026-01-01T00:00:00Z"),
    ],
    allocations={"team-a/a": "subnet-1", "team-a/b": "subnet-2"},
    available=[],
    total=2,
    used=2,
    availableCount=0,
    pending=1,
    exhausted=_no_capacity("1 request(s) pending; 0 item(s) available of 2"),
)

test_duplicate_items = _test(
    "test-resourcepool-duplicate-items",
    xr=_pool(["subnet-2", "subnet-1", "subnet-2", "subnet-3", "subnet-1"]),
    requests=[_request("only", "2026-01-01T00:00:00Z")],
    allocations={"team-a/only": "subnet-2"},
    available=["subnet-1", "subnet-3"],
    total=3,
    used=1,
    availableCount=2,
    pending=0,
    exhausted=_capacity_available("1 granted, 2 available of 3"),
)

test_empty_inventory = _test(
    "test-resourcepool-empty-inventory",
    xr=_pool([]),
    requests=[
        _request("first", "2026-01-01T00:00:00Z"),
        _request("second", "2026-01-01T00:00:01Z"),
    ],
    allocations={},
    available=[],
    total=0,
    used=0,
    availableCount=0,
    pending=2,
    exhausted=_no_capacity("2 request(s) pending; 0 item(s) available of 0"),
)

# An empty pool that nobody asks for an item isn't exhausted.
test_empty_inventory_no_requests = _test(
    "test-resourcepool-empty-inventory-no-requests",
    xr=_pool([]),
    requests=[],
    allocations={},
    available=[],
    total=0,
    used=0,
    availableCount=0,
    pending=0,
    exhausted=_capacity_available("0 granted, 0 available of 0"),
)

# The two older requests aren't this pool's: one names another pool, the other
# is in another namespace. With one item in the pool, neither takes it, and
# neither is pending.
test_foreign_requests = _test(
    "test-resourcepool-foreign-requests",
    xr=_pool(["subnet-1"]),
    requests=[
        _request("other-pool", "2026-01-01T00:00:00Z", pool="address-pool"),
        _request("other-namespace", "2026-01-01T00:00:01Z", namespace="team-b"),
        _request("own", "2026-01-01T00:00:02Z"),
    ],
    allocations={"team-a/own": "subnet-1"},
    available=[],
    total=1,
    used=1,
    availableCount=0,
    pending=0,
    exhausted=_capacity_available("1 granted, 0 available of 1"),
)
