from pathlib import Path

import yaml

from .model.io.upbound.dev.meta.compositiontest import v1alpha1 as compositiontest
from .model.io.k8s.apimachinery.pkg.apis.meta import v1 as k8s

API_VERSION = "example.upbound.io/v1alpha1"


def _composition():
    """The package's composition, able to render without AWS.

    The program runs in a container that has this directory only, so
    composition.yaml is a link to the package's file. Two things differ from it:
    the query has no credentials, and it is skipped when its target already has
    data. So the result that a test puts into status.discovered reaches
    compose-poolsource as the query's would. An empty result can't be shown this
    way, because an empty target doesn't count as data.
    """
    composition = yaml.safe_load(
        (Path(__file__).parent / "composition.yaml").read_text()
    )
    (query,) = [
        step
        for step in composition["spec"]["pipeline"]
        if step["functionRef"]["name"] == "upbound-function-aws-query"
    ]
    del query["credentials"]
    query["input"]["skipQueryWhenTargetHasData"] = True
    return composition


def _observed_pool(name, namespace, inventory, allocations):
    """The composed pool as an earlier reconcile left it, with its grants."""
    return {
        "apiVersion": API_VERSION,
        "kind": "ResourcePool",
        "metadata": {
            "name": name,
            "namespace": namespace,
            "annotations": {"crossplane.io/composition-resource-name": "pool"},
        },
        "spec": {"inventory": inventory},
        "status": {"allocations": allocations},
    }


def _test(
    name,
    *,
    source,
    namespace,
    spec,
    discovered,
    inventory,
    drifted,
    condition,
    observedPool=None,
    earlierStatus=None,
):
    """One render of a source: the pool it composes, and its own status.

    The render merges the status of xr into the result, so what a function drops
    from it still shows. With earlierStatus, the rest of the status that an
    earlier reconcile left, xr has no status. A copy of it in extraResources has
    it instead: the functions get the copy, the rendered status is exactly what
    they return, and status.discovered is asserted too.
    """
    xr = {
        "apiVersion": API_VERSION,
        "kind": "AWSResourcePoolSource",
        "metadata": {"name": source, "namespace": namespace},
        "spec": spec,
    }
    status = {"discovered": discovered}
    if earlierStatus is None:
        xr["status"] = status
        extraResources = None
        returned = {}
    else:
        extraResources = [{**xr, "status": {**earlierStatus, **status}}]
        returned = status
    return compositiontest.CompositionTest(
        metadata=k8s.ObjectMeta(name=name),
        spec=compositiontest.Spec(
            composition=_composition(),
            xrdPath="apis/awsresourcepoolsource/definition.yaml",
            timeoutSeconds=120,
            validate=False,
            xr=xr,
            extraResources=extraResources,
            observedResources=[observedPool] if observedPool else None,
            assertResources=[
                {
                    "apiVersion": API_VERSION,
                    "kind": "ResourcePool",
                    "metadata": {
                        "name": source,
                        "namespace": namespace,
                        "annotations": {
                            "crossplane.io/composition-resource-name": "pool"
                        },
                    },
                    "spec": {"(keys(@))": ["inventory"], "inventory": inventory},
                },
                {
                    "apiVersion": API_VERSION,
                    "kind": "AWSResourcePoolSource",
                    "metadata": {"name": source, "namespace": namespace},
                    # The pool is all that a source composes.
                    "spec": {
                        "crossplane": {
                            "resourceRefs": [
                                {
                                    "apiVersion": API_VERSION,
                                    "kind": "ResourcePool",
                                    "name": source,
                                }
                            ]
                        }
                    },
                    "status": {
                        **returned,
                        "inventoryCount": len(inventory),
                        "drifted": drifted,
                        "poolRef": source,
                        "(conditions[?type == 'Drifted'])": [
                            {"type": "Drifted", **condition}
                        ],
                    },
                },
            ],
        ),
    )


# `up` finds the tests as module-level variables, one per test, not in a list.

# Without itemField the identifiers are the items, in the order of the query.
test_in_sync = _test(
    "test-awsresourcepoolsource-in-sync",
    source="account-vpcs",
    namespace="default",
    spec={"region": "us-west-1", "parameters": {"typeName": "AWS::EC2::VPC"}},
    discovered=[
        {"identifier": "vpc-0d3e4f", "properties": {"CidrBlock": "10.1.0.0/16"}},
        {"identifier": "vpc-0a1b2c", "properties": {"CidrBlock": "10.0.0.0/16"}},
    ],
    inventory=["vpc-0d3e4f", "vpc-0a1b2c"],
    drifted=[],
    condition={
        "status": "False",
        "reason": "InSync",
        "message": "2 item(s) discovered; inventory matches the query",
    },
)

# The result of the query stays in the status as it is, next to what the source
# adds. Its own fields and its condition are new, whatever they were before.
test_discovered = _test(
    "test-awsresourcepoolsource-discovered",
    source="shared-vpcs",
    namespace="team-b",
    spec={"region": "eu-west-1", "parameters": {"typeName": "AWS::EC2::VPC"}},
    discovered=[
        {
            "identifier": "vpc-0c7d8e",
            "properties": {
                "CidrBlock": "10.2.0.0/16",
                "EnableDnsSupport": True,
                "Tags": [{"Key": "pool", "Value": "shared"}],
            },
        },
        {"identifier": "vpc-0f9a0b", "properties": {"CidrBlock": "10.3.0.0/16"}},
        {"identifier": "without-properties"},
    ],
    earlierStatus={
        "inventoryCount": 1,
        "drifted": ["vpc-0a1b2c"],
        "poolRef": "another-pool",
        "conditions": [
            {
                "type": "Drifted",
                "status": "True",
                "reason": "OrphanedGrants",
                "message": "1 granted item(s) no longer returned by the query, "
                "retained in inventory: ['vpc-0a1b2c']",
                "lastTransitionTime": "2026-01-01T00:00:00Z",
            }
        ],
    },
    inventory=["vpc-0c7d8e", "vpc-0f9a0b", "without-properties"],
    drifted=[],
    condition={
        "status": "False",
        "reason": "InSync",
        "message": "3 item(s) discovered; inventory matches the query",
    },
)

test_item_field = _test(
    "test-awsresourcepoolsource-item-field",
    source="subnet-cidrs",
    namespace="team-a",
    spec={
        "region": "eu-central-1",
        "parameters": {"typeName": "AWS::EC2::Subnet", "hydrate": "true"},
        "itemField": "properties.CidrBlock",
    },
    discovered=[
        {"identifier": "subnet-1", "properties": {"CidrBlock": "10.0.2.0/24"}},
        {"identifier": "subnet-2", "properties": {"CidrBlock": "10.0.1.0/24"}},
        {"identifier": "subnet-3", "properties": {"CidrBlock": "10.0.3.0/24"}},
    ],
    inventory=["10.0.2.0/24", "10.0.1.0/24", "10.0.3.0/24"],
    drifted=[],
    condition={
        "status": "False",
        "reason": "InSync",
        "message": "3 item(s) discovered; inventory matches the query",
    },
)

# What has no usable value in the item field is left out, and a value that
# several entries have counts once.
test_unusable_entries = _test(
    "test-awsresourcepoolsource-unusable-entries",
    source="subnet-cidrs",
    namespace="team-a",
    spec={"region": "eu-central-1", "itemField": "properties.CidrBlock"},
    discovered=[
        {"identifier": "subnet-1", "properties": {"CidrBlock": "10.0.2.0/24"}},
        {"identifier": "without-the-field", "properties": {"VpcId": "vpc-1"}},
        {"identifier": "without-properties"},
        {"identifier": "properties-not-a-map", "properties": "CidrBlock"},
        {"identifier": "empty", "properties": {"CidrBlock": ""}},
        {"identifier": "a-number", "properties": {"CidrBlock": 10}},
        {"identifier": "a-list", "properties": {"CidrBlock": ["10.0.9.0/24"]}},
        {"identifier": "subnet-2", "properties": {"CidrBlock": "10.0.1.0/24"}},
        {"identifier": "duplicate", "properties": {"CidrBlock": "10.0.2.0/24"}},
    ],
    inventory=["10.0.2.0/24", "10.0.1.0/24"],
    drifted=[],
    condition={
        "status": "False",
        "reason": "InSync",
        "message": "2 item(s) discovered; inventory matches the query",
    },
)

# In the two cases with an observed pool the query's result stays in the XR: with
# a copy of the XR in extraResources the pool would silently not be observed.

# vpc-0a1b2c is granted, and the query doesn't return it any more.
test_drifted = _test(
    "test-awsresourcepoolsource-drifted",
    source="account-vpcs",
    namespace="default",
    spec={"region": "us-west-1"},
    discovered=[{"identifier": "vpc-0d3e4f"}, {"identifier": "vpc-0b5c6d"}],
    observedPool=_observed_pool(
        "account-vpcs",
        "default",
        inventory=["vpc-0a1b2c", "vpc-0d3e4f"],
        allocations={"default/team-a-req": "vpc-0a1b2c"},
    ),
    inventory=["vpc-0d3e4f", "vpc-0b5c6d", "vpc-0a1b2c"],
    drifted=["vpc-0a1b2c"],
    condition={
        "status": "True",
        "reason": "OrphanedGrants",
        "message": "1 granted item(s) no longer returned by the query, "
        "retained in inventory: ['vpc-0a1b2c']",
    },
)

# vpc-0a1b2c is granted and the query returns it. vpc-0d3e4f has gone from the
# query without a grant, so it leaves the inventory and is no drift.
test_granted_in_sync = _test(
    "test-awsresourcepoolsource-granted-in-sync",
    source="account-vpcs",
    namespace="default",
    spec={"region": "us-west-1"},
    discovered=[{"identifier": "vpc-0b5c6d"}, {"identifier": "vpc-0a1b2c"}],
    observedPool=_observed_pool(
        "account-vpcs",
        "default",
        inventory=["vpc-0a1b2c", "vpc-0d3e4f"],
        allocations={"default/team-a-req": "vpc-0a1b2c"},
    ),
    inventory=["vpc-0b5c6d", "vpc-0a1b2c"],
    drifted=[],
    condition={
        "status": "False",
        "reason": "InSync",
        "message": "2 item(s) discovered; inventory matches the query",
    },
)
