# PooledSecurityGroup — example pool consumer

A minimal, **standalone** Upbound project showing the intended end-to-end usage of
the [Resource Allocator](../../README.md): draw a real resource id from a pool and
build something with it.

A `PooledSecurityGroup` draws **one VPC id** from a `ResourcePool` and provisions a
single AWS `SecurityGroup` in that VPC — in one apply:

```
PooledSecurityGroup (you apply this)
 ├─ ResourceRequest (poolRef label)  ──▶  Granted: vpc-…   (drawn from the pool)
 └─ SecurityGroup   (ec2.aws.m.upbound.io, vpcId = the granted VPC)
```

The XR composes its own `ResourceRequest` to ask the pool, waits for the grant,
then composes the `SecurityGroup`. Deleting the `PooledSecurityGroup`
garbage-collects both children (releasing the VPC back to the pool and deleting the
SecurityGroup) via ownerReferences.

`SecurityGroup` is deliberately the *smallest* resource that consumes a `vpcId`
directly — no subnet/AMI plumbing — so the example stays focused on the pool
mechanics rather than AWS networking.

## Standalone by design

This is its **own** Upbound project (its own `upbound.yaml`). It is **not** packaged
into, or installed with, the Resource Allocator Configuration — installing the pool
never rolls these resources out. The parent `up project build` ignores everything
under `examples/`. Build and run it explicitly:

```bash
cd examples/consumer
up project run --local      # builds + installs into its own dev control plane
```

## Prerequisites

In the target namespace (`default` in the example):

1. **The Resource Allocator installed**, and a pool to draw from — either a
   hand-curated `ResourcePool` or an `AWSResourcePoolSource` — **named to match
   `spec.poolRef`** (the example uses `account-vpcs`).
2. **`provider-aws-ec2`** installed (declared as a dependency of this project, so
   `up project run` installs it for you).
3. **An AWS `ProviderConfig`** named by `spec.providerConfigName` (`default`) and a
   creds Secret **in the same namespace** — see [`examples/setup/providerconfig.yaml`](examples/setup/providerconfig.yaml).
   A namespaced `ProviderConfig` (`aws.m.upbound.io`) reads its Secret from its own
   namespace.

### Installing the pool and consumer on one control plane (local dev)

The pool and consumer are separate projects but must run on the **same** control
plane. `up project run --local` gives each project its **own** KIND cluster with a
private in-cluster registry that only its own `--local` run can populate — and
`--use-current-context` can **not** push into another project's local registry
(it 404s on unpack). The reliable way to co-locate them is to point both `--local`
runs at one named control plane with `--control-plane-name`:

```bash
# pool first (creates/uses the `up-pool` control plane)
cd /path/to/pool
up project run --local --control-plane-name up-pool

# then the consumer, into the SAME control plane
cd examples/consumer
up project run --local --control-plane-name up-pool
```

Each `--local` run populates that control plane's registry through its privileged
bring-up path, so both packages resolve. (To install onto a real, non-dev control
plane instead, publish the packages and apply `Configuration` resources.)

## Run it

```bash
# 1. creds Secret — ~/.aws/credentials is already an AWS shared-credentials INI,
#    so create it straight from the file (same namespace as the ProviderConfig;
#    expects a [default] profile with static keys). Never commit it.
kubectl create secret generic aws-creds -n default \
  --from-file=credentials="$HOME/.aws/credentials"

# 2. ProviderConfig + a pool named account-vpcs (source or hand-curated)
kubectl apply -f examples/setup/providerconfig.yaml

# 3. the consumer
kubectl apply -f examples/pooledsecuritygroup/example.yaml

# 4. watch the chain
kubectl get pooledsecuritygroup,resourcerequest,securitygroup.ec2.aws.m.upbound.io -n default
```

Once granted you'll see, e.g.:

```console
$ kubectl get pooledsecuritygroup team-a-sg -n default \
    -o jsonpath='{.status}'
{"phase":"Bound","grantedVpc":"vpc-0e21cb…","securityGroupId":"sg-0949d04…"}
```

## API

### PooledSecurityGroup (`example.upbound.io/v1alpha1`)

| Field | Description |
|-------|-------------|
| `spec.poolRef` | Name of the `ResourcePool` to draw a VPC id from (same namespace, **required**). |
| `spec.region` | AWS region for the SecurityGroup; must match the pooled VPCs' region (**required**). |
| `spec.description` | SecurityGroup description (defaulted). |
| `spec.providerConfigName` | Namespaced AWS `ProviderConfig` to use (default `default`). |
| `status.phase` | `Bound` once granted and the SG is composed, else `Pending`. |
| `status.grantedVpc` | The VPC id granted by the pool. |
| `status.securityGroupId` | The AWS `sg-…` id, once known. |
| condition `Bound` | `True`/`VpcGranted`, or `False`/`AwaitingGrant`. |

## Testing

```bash
cd functions/compose-consumer && python -m pytest test_resolve.py   # pure builders
```

The live chain (Source → Pool → Request → SecurityGroup in a real VPC, plus
cascade delete) was verified end-to-end against live AWS on a local control plane.
