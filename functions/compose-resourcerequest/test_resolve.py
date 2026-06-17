"""Unit tests for the pure grant-resolution logic in main.resolve.

Run: python -m pytest functions/compose-resourcerequest/test_resolve.py
"""

from main import resolve

NS = "platform"
POOL = "account-pool"


def _pool(allocations, name=POOL, ns=NS):
    return {
        "metadata": {"name": name, "namespace": ns},
        "status": {"allocations": allocations},
    }


def test_pool_not_found():
    found, item = resolve([], POOL, NS, f"{NS}/req-1")
    assert found is False and item is None


def test_pool_wrong_namespace_not_found():
    pools = [_pool({f"{NS}/req-1": "vpc-a"}, ns="other")]
    found, item = resolve(pools, POOL, NS, f"{NS}/req-1")
    assert found is False and item is None


def test_granted():
    pools = [_pool({f"{NS}/req-1": "vpc-a"})]
    found, item = resolve(pools, POOL, NS, f"{NS}/req-1")
    assert found is True and item == "vpc-a"


def test_pending_pool_found_no_grant():
    pools = [_pool({f"{NS}/req-2": "vpc-a"})]
    found, item = resolve(pools, POOL, NS, f"{NS}/req-1")
    assert found is True and item is None


def test_empty_status_allocations():
    pools = [{"metadata": {"name": POOL, "namespace": NS}, "status": {}}]
    found, item = resolve(pools, POOL, NS, f"{NS}/req-1")
    assert found is True and item is None


def test_selects_correct_pool_among_many():
    pools = [
        _pool({f"{NS}/req-1": "wrong"}, name="other-pool"),
        _pool({f"{NS}/req-1": "vpc-a"}, name=POOL),
    ]
    found, item = resolve(pools, POOL, NS, f"{NS}/req-1")
    assert found is True and item == "vpc-a"
