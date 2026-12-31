# Source — local run

`AWSResourcePoolSource` runs `function-aws-query` to discover live AWS resources
and composes a `ResourcePool` of the same name with the discovered IDs as
inventory. Requests target that pool exactly as in the pool kernel
([`../pool/local-run.md`](../pool/local-run.md)).

**One-time setup** — the query step needs an AWS credentials Secret in the dev
control plane. It is the only identity that the composition supports, and all sources
of the control plane share it. Without it a source is `Synced=False` and composes no pool.
Your `~/.aws/credentials` is already an AWS shared-credentials INI, so create the
Secret straight from it (never committed; it copies every profile in the file, and
expects a `[default]` profile with static keys):

```bash
kubectl --context kind-up-pool create secret generic aws-creds \
  -n crossplane-system --from-file=credentials="$HOME/.aws/credentials"
```

**Run it:**
```bash
kubectl apply -f examples/awsresourcepoolsource/example.yaml   # discovers VPCs in us-west-1
kubectl apply -f examples/awsresourcepoolsource/request.yaml   # claims one

# the source mirrors live AWS into a ResourcePool of the same name
kubectl get awsresourcepoolsource account-vpcs -n default \
  -o jsonpath='{.status.inventoryCount} discovered, drifted={.status.drifted}{"\n"}'
kubectl get resourcepool account-vpcs -n default -o jsonpath='{.spec.inventory}{"\n"}'
```

The example has `hydrate: "false"`, which is enough for a pool of identifiers. For
`spec.filters`, or an `itemField` such as `properties.CidrBlock`, set it to `"true"`:
otherwise nothing matches and the pool is empty.

**Protect-grants drift** — if a granted resource vanishes from the query, the
source keeps it in inventory (so the live grant survives) and flags it:
```bash
# repoint to a region without the granted VPCs -> they become protected orphans
kubectl patch awsresourcepoolsource account-vpcs -n default --type=merge \
  -p '{"spec":{"region":"eu-central-1"}}'
# -> status.drifted lists the granted-but-vanished IDs, Drifted=True,
#    pool inventory still contains them, requests stay Granted (no flap).
kubectl patch awsresourcepoolsource account-vpcs -n default --type=merge \
  -p '{"spec":{"region":"us-west-1"}}'   # revert -> drift clears
```

Deleting the `AWSResourcePoolSource` garbage-collects its composed `ResourcePool`
(ownerReference cascade).

## Verified end-to-end (live, acct 609897127049 / us-west-1)
- Discovered 8 VPCs; composed pool inventory matched `aws ec2 describe-vpcs` exactly.
- Two requests granted distinct VPC IDs from the discovered pool.
- Protect-grants: granted VPCs removed from the query were retained in inventory,
  surfaced in `status.drifted` + `Drifted=True`, with no grant flap; drift cleared
  on revert.
- ownerRef cascade delete confirmed.
