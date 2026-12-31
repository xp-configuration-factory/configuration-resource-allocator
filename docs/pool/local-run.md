# Pool — local run

The pool kernel (`ResourcePool` + `ResourceRequest`) running on a local KIND dev
control plane (`up project run --local`). The behaviors below were verified
end-to-end against it.

## Set it up

From the root of the repository, with Docker running:

```bash
up project run --local      # creates the kubectl context kind-up-pool

kubectl --context kind-up-pool apply -f examples/resourcepool/example.yaml
kubectl --context kind-up-pool apply -f examples/resourcerequest/example.yaml   # team-a-req

# two more requests; the pool has two items, so the last one waits
for name in team-b-req team-c-req; do
kubectl --context kind-up-pool apply -f - <<EOF
apiVersion: example.upbound.io/v1alpha1
kind: ResourceRequest
metadata: {name: $name, namespace: default, labels: {poolRef: account-pool}}
spec: {}
EOF
done
```

## Inspect it

```bash
kubectl config use-context kind-up-pool

# the pool's grant ledger + counts
kubectl get resourcepool account-pool -n default -o yaml | yq '.status'

# who got what
kubectl get resourcerequest -n default \
  -o custom-columns='NAME:.metadata.name,PHASE:.status.phase,GRANTED:.status.granted'

# conditions
kubectl get resourcepool account-pool -n default -o yaml | yq '.status.conditions'
```

### What it shows
Pool `account-pool` has inventory `[vpc-0a1b2c, vpc-0d3e4f]` (capacity 2):
- `team-a-req` → `vpc-0a1b2c` (Granted)
- `team-b-req` → `vpc-0d3e4f` (Granted)
- `team-c-req` → Pending (pool exhausted). It is `Ready` all the same: only `Granted`
  says whether a request has an item.

### Play with it
```bash
# add a request (Pending until capacity frees)
kubectl apply -f - <<'EOF'
apiVersion: example.upbound.io/v1alpha1
kind: ResourceRequest
metadata: {name: team-f-req, namespace: default, labels: {poolRef: account-pool}}
spec: {}
EOF

# free a slot -> the oldest pending request is promoted (observed after ~20s)
kubectl delete resourcerequest team-b-req -n default

# expand capacity -> a pending request is granted
kubectl patch resourcepool account-pool -n default --type=merge \
  -p '{"spec":{"inventory":["vpc-0a1b2c","vpc-0d3e4f","vpc-0e5f6a"]}}'
```

## Verified behaviors
- Grant: distinct inventory items assigned to requests; ledger in `pool.status.allocations`.
- Exhaustion: surplus requests stay `Pending`, pool reports `Exhausted=True`.
- Reclaim + FIFO auto-promotion: deleting a granted request frees its item and the
  oldest pending request is promoted automatically (observed ~20s, no manual poke).
- Sticky grants: surviving requests keep their item across reconciles.
- Convergence is eventual, as expected for status-mediated coordination: usually within
  seconds, and about a minute for some when many requests come at once.

## Note: an earlier XRD corruption was caused by a full disk (not the package)

During an earlier run the ResourcePool XRD landed in the cluster corrupted —
`status.used` was truncated to the string `"descri"` (a cut-off "description"),
`RenderCRD` failed, and the ResourceRequest XRD was missing. It looked like an
`up` packaging bug, but investigation disproved that:

- The **source, generated models, built package, and the actually-installed
  package** (extracted from the in-cluster registry) are all **byte-correct**:
  `used: {type: integer}`, both XRDs present.
- The kind node's disk was at **100% (0 bytes free)**; `crossplane-apollo`'s
  postgres logged `No space left on device`, and the first `up project run`
  failed installing crossplane with a write timeout.

A truncated 6-character value and a dropped object are the signature of failed
etcd/API-server writes on a full disk — not a logic bug. **Resolution:** free
Docker disk (`docker builder prune -f && docker image prune -a -f`), recreate the
cluster, and `up project run --local` installs the correct package cleanly with
**no workaround** — verified: both XRDs `Established`, `used: integer`, all
crossplane-system pods Running, and grant/exhaustion behavior working end-to-end.

Keep an eye on Docker disk headroom before running a local control plane.
