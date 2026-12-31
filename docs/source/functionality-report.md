# Functionality Report — AWSResourcePoolSource

Acid test of the discovery layer, run against a **live** local control plane
(`kind-up-pool`, Crossplane v2.3.1) **and live AWS** (read-only, a `ListResources` of
`AWS::EC2::VPC` via `function-aws-query`, account 609897127049 / `us-west-1`). Source
reconciles are forced via an annotation poke so the discovery + drift *logic* is exercised
deterministically (the system also converges on its own).

Harness: `tests/acid-test-source.sh` · raw results: `/tmp/acid-source-results.tsv`

## Verdict

**18 / 18 live scenarios pass.** Discovery → pool composition, exact match to the
live AWS resource set, the full source→pool→request allocation chain,
protect-grants drift (retain + flag + no flap + recovery), `itemField` extraction,
empty discovery, and ownerReference cascade delete all behave as designed.

The provider-agnostic extractor's pure logic is additionally covered by unit tests
(**10/10** at the time of this run). The current ones are the Go tests in
`functions/compose-poolsource/`; run them with `go test ./...` there, after
`up project build`.

## Results by group

| ID | Scenario | Result |
|----|----------|:--:|
| **A — discovery & composition** ||
| A1 | Source composes a `ResourcePool` of the **same name** | ✅ |
| A2 | Child pool created in the source's namespace | ✅ |
| A3 | Child pool carries an `ownerReference` to the source | ✅ |
| A4 | Pool `inventory` matches the live AWS VPC set **exactly** (cross-checked vs `aws ec2 describe-vpcs`) | ✅ |
| A5 | `status.inventoryCount` equals the live VPC count | ✅ |
| A6 | `status.poolRef` equals the source name | ✅ |
| A7 | `Drifted=False` (reason `InSync`) when inventory matches the query | ✅ |
| **B — allocation chain (source → pool → request)** ||
| B1 | A `ResourceRequest` (`poolRef` = source name) is `Granted` from the discovered pool | ✅ |
| B2 | The granted item is a member of the pool inventory | ✅ |
| B3 | Two requests receive **distinct** VPC IDs | ✅ |
| **C — protect-grants drift** ||
| C1 | A granted item vanishing from the query → `Drifted=True` (reason `OrphanedGrants`) | ✅ |
| C2 | `status.drifted` lists the granted-but-vanished item | ✅ |
| C3 | Pool `inventory` **retains** the granted item (protected) | ✅ |
| C4 | The grant does **not** flap — the request stays `Granted` on the same item | ✅ |
| C5 | Drift clears on recovery → `Drifted=False`, inventory back to the full discovered set | ✅ |
| **D — itemField extraction** ||
| D1 | `itemField: properties.VpcId` yields the same ID set as `identifier` | ✅ |
| **E — empty discovery** ||
| E1 | A region with no matching resources → `inventoryCount: 0`, no error, `Drifted=False` | ✅ |
| **F — lifecycle** ||
| F1 | Deleting the source garbage-collects its composed `ResourcePool` (ownerRef cascade) | ✅ |

## Notes

- **Live AWS dependency.** Unlike the pool kernel's acid test (fully
  deterministic, no external deps), this test reads the *actual* AWS VPC set at
  start and asserts the pool mirrors it — so it validates the real
  `function-aws-query` → extractor → `ResourcePool` path end-to-end, not a mock.
- **Drift is simulated by repointing the query region** (`us-west-1` →
  `eu-central-1`, which has no VPCs): the granted `us-west-1` VPCs leave the
  result set while still granted, exercising the ProtectGrants path, then
  reverting restores them.
- **Convergence is two-hop and eventual** (source → pool ledger → request); the
  harness pokes and waits for both hops before asserting grant distinctness.

## What's solid

Discovery and exact mirroring of the live cloud resource set, same-name pool
composition with ownerReference cascade, the full allocation chain on
discovered inventory, the ProtectGrants drift policy (retain in-use items, surface
them via `status.drifted` + the `Drifted` condition, no grant flap, clean
recovery), configurable `itemField` extraction, and empty-discovery handling all
behave exactly as designed.
