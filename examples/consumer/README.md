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
# pure unit tests for the manifest builders (no cluster needed)
cd functions/compose-consumer && python -m pytest test_resolve.py

# live acid test — full chain against kind-up-pool + live AWS
../../tests/acid-test-consumer.sh
```

### Functionality (live acid test)

`tests/acid-test-consumer.sh` drives the whole consumer chain against a local
control plane **and live AWS** (a real `SecurityGroup` is created and deleted).
**19 / 19 scenarios pass:**

| Group | Covers |
|-------|--------|
| **A — bind chain** | consumer composes a same-named `ResourceRequest`; it's `Granted` from the pool; XR goes `Bound`; `grantedVpc` matches the grant and is a pool member; `Bound`/`VpcGranted` condition; request owned by the XR (cascade). |
| **B — SecurityGroup in the granted VPC** | SG composed (same name); `forProvider.vpcId` == granted VPC; SG `Ready` with an external id; `securityGroupId` propagated to the XR; **AWS truth** — the SG really exists in that VPC; SG owned by the XR. |
| **C — pending** | against an empty pool the XR stays `Pending`, `Bound=False`/`AwaitingGrant`, and **no** SecurityGroup is composed. |
| **D — cascade release** | deleting the XR deprovisions the SG (proven by the MR finalizer clearing — upjet removes it only after the AWS delete), GCs the `ResourceRequest`, and the pool reclaims the VPC (`used → 0`). |

> The deletion check keys off the SecurityGroup MR's finalizer rather than polling
> `describe-security-groups` — EC2's read-after-delete path is eventually consistent
> and can echo a just-deleted SG for minutes, but upjet clears the finalizer only
> once the AWS delete has actually succeeded.
