# Source — local run

`AWSResourcePoolSource` runs `function-aws-query` to discover live AWS resources
and composes a `ResourcePool` of the same name with the discovered IDs as
inventory. Requests target that pool exactly as in the pool kernel
([`../pool/local-run.md`](../pool/local-run.md)).

**One-time setup** — the query step needs an AWS credentials Secret in the dev
control plane (built from `~/.aws/credentials`, never committed):

```bash
python3 - <<'PY' | kubectl --context kind-up-pool apply -f -
import base64, configparser, os
c = configparser.ConfigParser(); c.read(os.path.expanduser("~/.aws/credentials"))
d = c["default"]
ini = f"[default]\naws_access_key_id = {d['aws_access_key_id']}\naws_secret_access_key = {d['aws_secret_access_key']}\n"
print(f"""apiVersion: v1
kind: Secret
metadata: {{name: aws-creds, namespace: crossplane-system}}
type: Opaque
data: {{credentials: {base64.b64encode(ini.encode()).decode()}}}""")
PY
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
