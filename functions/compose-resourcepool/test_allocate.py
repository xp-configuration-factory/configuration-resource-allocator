"""Unit tests for the pure allocation logic in main.allocate.

These exercise the allocator directly (no SDK harness), which is the real
correctness gate for the pool's behavior.

Run: python -m pytest functions/compose-resourcepool/test_allocate.py
"""

from main import allocate

NS = "platform"
POOL = "account-pool"


def _req(name, ts, pool=POOL, ns=NS):
    return {
        "metadata": {
            "name": name,
            "namespace": ns,
            "creationTimestamp": ts,
            "labels": {"poolRef": pool},
        },
    }


def _key(name, ns=NS):
    return f"{ns}/{name}"


def test_empty_pool_no_requests():
    out = allocate([], {}, [], NS, POOL)
    assert out == {
        "allocations": {},
        "available": [],
        "total": 0,
        "used": 0,
        "availableCount": 0,
        "pending": 0,
    }


def test_partial_fill():
    reqs = [_req("req-1", "t0")]
    out = allocate(["vpc-a", "vpc-b"], {}, reqs, NS, POOL)
    assert out["allocations"] == {_key("req-1"): "vpc-a"}
    assert out["available"] == ["vpc-b"]
    assert out["used"] == 1 and out["availableCount"] == 1 and out["pending"] == 0


def test_exhaustion_pending():
    reqs = [_req("req-1", "t0"), _req("req-2", "t1"), _req("req-3", "t2")]
    out = allocate(["vpc-a", "vpc-b"], {}, reqs, NS, POOL)
    assert out["allocations"] == {_key("req-1"): "vpc-a", _key("req-2"): "vpc-b"}
    assert out["pending"] == 1
    assert out["available"] == []


def test_fifo_order_by_creation_timestamp():
    # req-late created after req-early but listed first -> req-early wins the item.
    reqs = [_req("req-late", "t2"), _req("req-early", "t1")]
    out = allocate(["vpc-a"], {}, reqs, NS, POOL)
    assert out["allocations"] == {_key("req-early"): "vpc-a"}
    assert out["pending"] == 1


def test_sticky_across_reconcile():
    # Prior grant must survive when a new request appears.
    prior = {_key("req-1"): "vpc-a"}
    reqs = [_req("req-1", "t0"), _req("req-2", "t1")]
    out = allocate(["vpc-a", "vpc-b"], prior, reqs, NS, POOL)
    assert out["allocations"][_key("req-1")] == "vpc-a"  # unchanged
    assert out["allocations"][_key("req-2")] == "vpc-b"


def test_reclaim_and_auto_promote():
    # req-1 had vpc-a, then was deleted; req-3 (oldest pending) is promoted to it.
    prior = {_key("req-1"): "vpc-a", _key("req-2"): "vpc-b"}
    reqs = [_req("req-2", "t1"), _req("req-3", "t2")]  # req-1 gone
    out = allocate(["vpc-a", "vpc-b"], prior, reqs, NS, POOL)
    assert out["allocations"] == {_key("req-2"): "vpc-b", _key("req-3"): "vpc-a"}
    assert out["pending"] == 0


def test_inventory_expansion_grants_pending():
    prior = {_key("req-1"): "vpc-a", _key("req-2"): "vpc-b"}
    reqs = [_req("req-1", "t0"), _req("req-2", "t1"), _req("req-3", "t2")]
    out = allocate(["vpc-a", "vpc-b", "vpc-c"], prior, reqs, NS, POOL)
    assert out["allocations"][_key("req-3")] == "vpc-c"
    assert out["pending"] == 0


def test_duplicate_inventory_deduped():
    reqs = [_req("req-1", "t0"), _req("req-2", "t1")]
    out = allocate(["vpc-a", "vpc-a", "vpc-b"], {}, reqs, NS, POOL)
    assert out["total"] == 2
    assert out["allocations"] == {_key("req-1"): "vpc-a", _key("req-2"): "vpc-b"}


def test_in_use_item_removed_from_inventory_reclaims_grant():
    # vpc-a was granted to req-1, but admin removed vpc-a from inventory.
    prior = {_key("req-1"): "vpc-a"}
    reqs = [_req("req-1", "t0")]
    out = allocate(["vpc-b"], prior, reqs, NS, POOL)
    # req-1 loses vpc-a, gets re-allocated the only remaining item vpc-b.
    assert out["allocations"] == {_key("req-1"): "vpc-b"}


def test_other_pool_requests_ignored():
    reqs = [_req("mine", "t0"), _req("theirs", "t1", pool="other-pool")]
    out = allocate(["vpc-a", "vpc-b"], {}, reqs, NS, POOL)
    assert out["allocations"] == {_key("mine"): "vpc-a"}
    assert out["used"] == 1


def test_other_namespace_requests_ignored():
    reqs = [_req("mine", "t0"), _req("elsewhere", "t1", ns="other-ns")]
    out = allocate(["vpc-a"], {}, reqs, NS, POOL)
    assert out["allocations"] == {_key("mine"): "vpc-a"}
    assert out["used"] == 1


def test_stale_grant_for_deleted_request_dropped():
    prior = {_key("ghost"): "vpc-a"}  # request no longer exists
    reqs = [_req("req-1", "t0")]
    out = allocate(["vpc-a", "vpc-b"], prior, reqs, NS, POOL)
    assert _key("ghost") not in out["allocations"]
    assert out["allocations"][_key("req-1")] == "vpc-a"


def test_missing_creation_timestamp_sorts_last():
    reqs = [_req("no-ts", None), _req("has-ts", "t1")]
    out = allocate(["vpc-a"], {}, reqs, NS, POOL)
    assert out["allocations"] == {_key("has-ts"): "vpc-a"}
