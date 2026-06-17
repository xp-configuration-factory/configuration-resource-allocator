from .model.io.upbound.dev.meta.compositiontest import v1alpha1 as compositiontest
from .model.io.k8s.apimachinery.pkg.apis.meta import v1 as k8s


def _request(name, ts):
    return {
        "apiVersion": "example.upbound.io/v1alpha1",
        "kind": "ResourceRequest",
        "metadata": {
            "name": name,
            "namespace": "default",
            "creationTimestamp": ts,
            "labels": {"poolRef": "account-pool"},
        },
        "spec": {},
    }


# account-pool has inventory [vpc-0a1b2c, vpc-0d3e4f] (capacity 2); three
# requests target it, so two are granted and one is left pending.
test = compositiontest.CompositionTest(
    metadata=k8s.ObjectMeta(
        name="test-resourcepool-exhaustion",
    ),
    spec=compositiontest.Spec(
        compositionPath="apis/resourcepool/composition.yaml",
        xrPath="examples/resourcepool/example.yaml",
        xrdPath="apis/resourcepool/definition.yaml",
        timeoutSeconds=120,
        validate=False,
        extraResources=[
            _request("req-1", "2026-01-01T00:00:00Z"),
            _request("req-2", "2026-01-01T00:00:01Z"),
            _request("req-3", "2026-01-01T00:00:02Z"),
        ],
        assertResources=[
            {
                "apiVersion": "example.upbound.io/v1alpha1",
                "kind": "ResourcePool",
                "metadata": {"name": "account-pool"},
                "status": {
                    "total": 2,
                    "used": 2,
                    "availableCount": 0,
                    "pending": 1,
                },
            }
        ],
    ),
)
