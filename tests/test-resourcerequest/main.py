from .model.io.upbound.dev.meta.compositiontest import v1alpha1 as compositiontest
from .model.io.k8s.apimachinery.pkg.apis.meta import v1 as k8s


# The request declares its pool via the `poolRef` label. The function reads that
# label, dynamically fetches the named pool (match_name), and reads its own grant
# from the pool's status ledger. We seed the granting pool as an extra resource.
test = compositiontest.CompositionTest(
    metadata=k8s.ObjectMeta(
        name="test-resourcerequest-granted",
    ),
    spec=compositiontest.Spec(
        compositionPath="apis/resourcerequest/composition.yaml",
        xrdPath="apis/resourcerequest/definition.yaml",
        timeoutSeconds=120,
        validate=False,
        xr={
            "apiVersion": "example.upbound.io/v1alpha1",
            "kind": "ResourceRequest",
            "metadata": {
                "name": "team-a-req",
                "namespace": "default",
                "labels": {"poolRef": "account-pool"},
            },
            "spec": {},
        },
        extraResources=[
            {
                "apiVersion": "example.upbound.io/v1alpha1",
                "kind": "ResourcePool",
                "metadata": {"name": "account-pool", "namespace": "default"},
                "status": {
                    "allocations": {"default/team-a-req": "vpc-0a1b2c"},
                },
            }
        ],
        assertResources=[
            {
                "apiVersion": "example.upbound.io/v1alpha1",
                "kind": "ResourceRequest",
                "metadata": {"name": "team-a-req"},
                "status": {"granted": "vpc-0a1b2c", "phase": "Granted"},
            }
        ],
    ),
)
