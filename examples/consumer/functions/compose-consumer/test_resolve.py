"""Unit tests for the pure manifest builders in the consumer function.

Run: python -m pytest test_resolve.py
These cover the SDK-free logic (manifest shape, label wiring, ProviderConfig
reference, defaults). The reconcile glue in compose() is exercised live by
tests/acid-test-consumer.sh.
"""

from main import (
    DEFAULT_DESCRIPTION,
    REQUEST_API_VERSION,
    REQUEST_KIND,
    SG_API_VERSION,
    SG_KIND,
    request_manifest,
    securitygroup_manifest,
)


def test_request_manifest_targets_pool_via_label():
    m = request_manifest("team-a", "default", "account-vpcs")
    assert m["apiVersion"] == REQUEST_API_VERSION
    assert m["kind"] == REQUEST_KIND
    assert m["metadata"]["name"] == "team-a"
    assert m["metadata"]["namespace"] == "default"
    # poolRef is a label (kernel's single source of truth), never a spec field.
    assert m["metadata"]["labels"]["poolRef"] == "account-vpcs"
    assert m["spec"] == {}


def test_securitygroup_manifest_places_sg_in_granted_vpc():
    m = securitygroup_manifest(
        "team-a", "default", "us-west-1", "vpc-0abc", "my sg", "default"
    )
    assert m["apiVersion"] == SG_API_VERSION
    assert m["kind"] == SG_KIND
    assert m["metadata"]["name"] == "team-a"
    assert m["metadata"]["namespace"] == "default"
    fp = m["spec"]["forProvider"]
    assert fp["region"] == "us-west-1"
    assert fp["vpcId"] == "vpc-0abc"
    assert fp["description"] == "my sg"


def test_securitygroup_provider_config_ref_requires_kind_and_name():
    m = securitygroup_manifest("x", "ns", "eu-central-1", "vpc-1", "d", "aws-prod")
    pcr = m["spec"]["providerConfigRef"]
    # The namespaced SecurityGroup CRD requires both kind and name.
    assert pcr["kind"] == "ProviderConfig"
    assert pcr["name"] == "aws-prod"


def test_securitygroup_description_defaults_when_blank():
    m = securitygroup_manifest("x", "ns", "us-west-1", "vpc-1", "", "default")
    assert m["spec"]["forProvider"]["description"] == DEFAULT_DESCRIPTION


def test_securitygroup_provider_config_defaults_when_blank():
    m = securitygroup_manifest("x", "ns", "us-west-1", "vpc-1", "d", "")
    assert m["spec"]["providerConfigRef"]["name"] == "default"
