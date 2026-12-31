from .model.io.upbound.dev.meta.compositiontest import v1alpha1 as compositiontest
from .model.io.k8s.apimachinery.pkg.apis.meta import v1 as k8s

API_VERSION = "example.upbound.io/v1alpha1"


def _request(name, namespace, labels):
    return {
        "apiVersion": API_VERSION,
        "kind": "ResourceRequest",
        "metadata": {"name": name, "namespace": namespace, "labels": labels},
        "spec": {},
    }


def _pool(name, namespace, allocations):
    return {
        "apiVersion": API_VERSION,
        "kind": "ResourcePool",
        "metadata": {"name": name, "namespace": namespace},
        "status": {"allocations": allocations},
    }


def _test(name, *, xr, pools, status, granted):
    """One render of a request, with its whole status asserted: a request that
    waits has no status.granted at all, which is what other compositions read."""
    return compositiontest.CompositionTest(
        metadata=k8s.ObjectMeta(name=name),
        spec=compositiontest.Spec(
            compositionPath="apis/resourcerequest/composition.yaml",
            xrdPath="apis/resourcerequest/definition.yaml",
            timeoutSeconds=120,
            validate=False,
            xr=xr,
            extraResources=pools,
            assertResources=[
                {
                    "apiVersion": API_VERSION,
                    "kind": "ResourceRequest",
                    "metadata": {
                        "name": xr["metadata"]["name"],
                        "namespace": xr["metadata"]["namespace"],
                    },
                    "status": {
                        "(sort(keys(@)))": sorted(["conditions", *status]),
                        **status,
                        "(conditions[?type == 'Granted'])": [
                            {"type": "Granted", **granted}
                        ],
                        # Ready says that the request is processed, not that it
                        # has an item: it is True in every case.
                        "(conditions[?type == 'Ready'].status)": ["True"],
                    },
                }
            ],
        ),
    )


# `up` finds the tests as module-level variables, one per test, not in a list.

# The request names its pool in the `poolRef` label. The function asks for that
# pool and reads the request's own grant from the pool's ledger; the pool is
# given as an extra resource.
test_granted = _test(
    "test-resourcerequest-granted",
    xr=_request("team-a-req", "default", {"poolRef": "account-pool"}),
    pools=[
        _pool(
            "account-pool",
            "default",
            {"default/other-req": "vpc-0d3e4f", "default/team-a-req": "vpc-0a1b2c"},
        ),
        _pool("other-pool", "default", {"default/team-a-req": "vpc-0ffff0"}),
    ],
    status={"granted": "vpc-0a1b2c", "phase": "Granted"},
    granted={
        "status": "True",
        "reason": "Allocated",
        "message": "granted vpc-0a1b2c from pool account-pool",
    },
)

# The pool has granted its items to others: one request in the same namespace,
# and one of the same name in another.
test_no_capacity = _test(
    "test-resourcerequest-no-capacity",
    xr=_request("web", "team-a", {"poolRef": "subnet-pool"}),
    pools=[
        _pool(
            "subnet-pool",
            "team-a",
            {"team-a/db": "subnet-1", "team-b/web": "subnet-2"},
        )
    ],
    status={"phase": "Pending"},
    granted={
        "status": "False",
        "reason": "Pending",
        "message": "no capacity in pool subnet-pool",
    },
)

test_pool_not_found = _test(
    "test-resourcerequest-pool-not-found",
    xr=_request("web", "team-a", {"poolRef": "subnet-pool"}),
    pools=[_pool("address-pool", "team-a", {"team-a/web": "10.0.0.0/24"})],
    status={"phase": "Pending"},
    granted={
        "status": "False",
        "reason": "PoolNotFound",
        "message": "pool 'subnet-pool' not found in namespace 'team-a'",
    },
)

# A pool serves the requests of its own namespace only.
test_pool_in_other_namespace = _test(
    "test-resourcerequest-pool-in-other-namespace",
    xr=_request("web", "team-a", {"poolRef": "subnet-pool"}),
    pools=[_pool("subnet-pool", "team-b", {"team-a/web": "subnet-1"})],
    status={"phase": "Pending"},
    granted={
        "status": "False",
        "reason": "PoolNotFound",
        "message": "pool 'subnet-pool' not found in namespace 'team-a'",
    },
)

test_no_pool_ref = _test(
    "test-resourcerequest-no-pool-ref",
    xr=_request("web", "team-a", {"team": "web"}),
    pools=[_pool("subnet-pool", "team-a", {"team-a/web": "subnet-1"})],
    status={"phase": "Pending"},
    granted={
        "status": "False",
        "reason": "NoPoolRef",
        "message": "request has no 'poolRef' label naming a ResourcePool",
    },
)
