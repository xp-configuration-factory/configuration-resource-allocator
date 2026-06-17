"""Pure unit tests for build_inventory — the correctness gate for the extractor.

Run from this directory: python -m pytest test_build_inventory.py
"""

from main import build_inventory


def _entry(identifier, **props):
    return {"identifier": identifier, "properties": {"VpcId": identifier, **props}}


def test_empty_discovery():
    inv, drift = build_inventory([], "identifier", {})
    assert inv == []
    assert drift == []


def test_extract_identifier_default():
    discovered = [_entry("vpc-a"), _entry("vpc-b")]
    inv, drift = build_inventory(discovered, "identifier", {})
    assert inv == ["vpc-a", "vpc-b"]
    assert drift == []


def test_dedupe_preserves_order():
    discovered = [_entry("vpc-a"), _entry("vpc-b"), _entry("vpc-a")]
    inv, _ = build_inventory(discovered, "identifier", {})
    assert inv == ["vpc-a", "vpc-b"]


def test_item_field_property_path():
    discovered = [
        _entry("vpc-a", CidrBlock="10.0.0.0/16"),
        _entry("vpc-b", CidrBlock="10.1.0.0/16"),
    ]
    inv, _ = build_inventory(discovered, "properties.CidrBlock", {})
    assert inv == ["10.0.0.0/16", "10.1.0.0/16"]


def test_missing_or_malformed_entries_skipped():
    discovered = [
        _entry("vpc-a"),
        {"properties": {"VpcId": "x"}},  # no identifier
        "not-a-dict",
        {"identifier": ""},  # empty
        {"identifier": 123},  # non-string
    ]
    inv, _ = build_inventory(discovered, "identifier", {})
    assert inv == ["vpc-a"]


def test_protect_grants_retains_orphan_and_reports_drift():
    # vpc-b is granted but no longer discovered → kept in inventory, reported.
    discovered = [_entry("vpc-a"), _entry("vpc-c")]
    child_allocations = {"default/req1": "vpc-b"}
    inv, drift = build_inventory(discovered, "identifier", child_allocations)
    assert inv == ["vpc-a", "vpc-c", "vpc-b"]  # discovered first, orphans appended
    assert drift == ["vpc-b"]


def test_granted_item_still_discovered_is_not_drift():
    discovered = [_entry("vpc-a"), _entry("vpc-b")]
    child_allocations = {"default/req1": "vpc-a"}
    inv, drift = build_inventory(discovered, "identifier", child_allocations)
    assert inv == ["vpc-a", "vpc-b"]
    assert drift == []


def test_orphan_drops_out_once_grant_released():
    # Simulate the next reconcile after the request was deleted: no allocations,
    # so the previously-orphaned vpc-b is no longer retained.
    discovered = [_entry("vpc-a"), _entry("vpc-c")]
    inv, drift = build_inventory(discovered, "identifier", {})
    assert inv == ["vpc-a", "vpc-c"]
    assert drift == []


def test_multiple_orphans_deduped():
    discovered = [_entry("vpc-a")]
    # two requests granted the same vanished item, plus a second vanished item
    child_allocations = {
        "default/r1": "vpc-x",
        "default/r2": "vpc-x",
        "default/r3": "vpc-y",
    }
    inv, drift = build_inventory(discovered, "identifier", child_allocations)
    assert inv == ["vpc-a", "vpc-x", "vpc-y"]
    assert drift == ["vpc-x", "vpc-y"]


def test_none_inputs_safe():
    inv, drift = build_inventory(None, "identifier", None)
    assert inv == []
    assert drift == []
