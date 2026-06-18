"""PooledSecurityGroup composition function (the example consumer).

Demonstrates the intended end-to-end usage of the Resource Allocator in one
resource. It composes two children:

  1. a ResourceRequest (kernel) labelled with the target pool — this is how you
     *ask* the pool for one VPC id; and
  2. once the request is Granted, an AWS SecurityGroup placed in that VPC.

The function reads the grant from the observed ResourceRequest child's status
(the proven nested-XR pattern: a child's live status arrives in
``req.observed.resources[...]``, absent on the first reconcile). The manifest
builders are pure functions (no SDK imports) so they can be unit-tested directly;
``compose`` is thin glue.
"""

from crossplane.function import resource, response
from crossplane.function.proto.v1 import run_function_pb2 as fnv1

# Kernel ResourceRequest we compose to draw an id from the pool.
REQUEST_API_VERSION = "example.upbound.io/v1alpha1"
REQUEST_KIND = "ResourceRequest"
REQUEST_RESOURCE_NAME = "request"  # key in desired/observed.resources, not the k8s name

# Namespaced (Crossplane v2) AWS SecurityGroup we provision in the granted VPC.
SG_API_VERSION = "ec2.aws.m.upbound.io/v1beta1"
SG_KIND = "SecurityGroup"
SG_RESOURCE_NAME = "sg"

DEFAULT_DESCRIPTION = "Managed by a PooledSecurityGroup (Resource Allocator example)"
DEFAULT_PROVIDER_CONFIG = "default"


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


def request_manifest(name: str, namespace: str, pool_ref: str) -> dict:
    """Build the ResourceRequest child. The target pool is selected via the
    ``poolRef`` label (the kernel's single source of truth), not a spec field."""
    return {
        "apiVersion": REQUEST_API_VERSION,
        "kind": REQUEST_KIND,
        "metadata": {
            "name": name,
            "namespace": namespace,
            "labels": {"poolRef": pool_ref},
        },
        "spec": {},
    }


def securitygroup_manifest(
    name: str,
    namespace: str,
    region: str,
    vpc_id: str,
    description: str,
    provider_config: str,
) -> dict:
    """Build the namespaced AWS SecurityGroup placed in the granted VPC."""
    return {
        "apiVersion": SG_API_VERSION,
        "kind": SG_KIND,
        "metadata": {"name": name, "namespace": namespace},
        "spec": {
            "forProvider": {
                "region": region,
                "vpcId": vpc_id,
                "description": description or DEFAULT_DESCRIPTION,
            },
            # Namespaced MR -> namespaced ProviderConfig in the same namespace.
            # providerConfigRef requires both kind and name.
            "providerConfigRef": {
                "kind": "ProviderConfig",
                "name": provider_config or DEFAULT_PROVIDER_CONFIG,
            },
        },
    }


def _observed_status(req, key: str) -> dict:
    """status of a composed child if it has been observed yet, else {}.

    Children are absent from req.observed.resources on the first reconcile (not
    created yet) — callers must tolerate an empty result.
    """
    if key not in req.observed.resources:
        return {}
    obj = resource.struct_to_dict(req.observed.resources[key].resource)
    return obj.get("status", {}) or {}


def compose(req: fnv1.RunFunctionRequest, rsp: fnv1.RunFunctionResponse):
    xr = resource.struct_to_dict(req.observed.composite.resource)
    meta = xr.get("metadata", {})
    name = meta.get("name", "")
    ns = meta.get("namespace", "")
    spec = xr.get("spec", {}) or {}
    pool_ref = spec.get("poolRef", "")
    region = spec.get("region", "")
    description = spec.get("description") or DEFAULT_DESCRIPTION
    provider_config = spec.get("providerConfigName") or DEFAULT_PROVIDER_CONFIG

    # 1. Always ask the pool: compose the ResourceRequest child.
    rsp.desired.resources[REQUEST_RESOURCE_NAME].resource.update(
        request_manifest(name, ns, pool_ref)
    )

    # 2. Read our grant from the observed request child (absent until granted).
    granted = _observed_status(req, REQUEST_RESOURCE_NAME).get("granted") or None

    # 3. Once granted, place the SecurityGroup in that VPC.
    sg_id = None
    if granted:
        rsp.desired.resources[SG_RESOURCE_NAME].resource.update(
            securitygroup_manifest(
                name, ns, region, granted, description, provider_config
            )
        )
        sg_id = (
            _observed_status(req, SG_RESOURCE_NAME).get("atProvider", {}) or {}
        ).get("id") or None

    # 4. Surface state on the XR.
    status = {"phase": "Bound" if granted else "Pending"}
    if granted:
        status["grantedVpc"] = granted
    if sg_id:
        status["securityGroupId"] = sg_id
    rsp.desired.composite.resource.update({"status": status})

    if granted:
        _set_condition(
            rsp,
            "Bound",
            True,
            "VpcGranted",
            f"granted {granted} from pool {pool_ref!r}; SecurityGroup composed",
        )
        response.normal(rsp, f"bound to {granted}")
    else:
        _set_condition(
            rsp,
            "Bound",
            False,
            "AwaitingGrant",
            f"waiting for a VPC id from pool {pool_ref!r}",
        )
        response.normal(rsp, f"awaiting grant from pool {pool_ref!r}")
