#!/usr/bin/env bash
# Acid test for the PooledSecurityGroup example consumer (examples/consumer).
# Drives the end-to-end consumer chain against a live control plane AND live AWS:
#   PooledSecurityGroup -> composes ResourceRequest -> Granted a VPC from a pool
#                       -> composes a SecurityGroup in that VPC (real AWS resource).
# Records PASS/FAIL with observed values. Reconciles are nudged via an annotation
# poke so the chain converges deterministically (it also self-heals on its own).
#
# Requires: kube context kind-up-pool with BOTH the pool kernel and the consumer
# (examples/consumer) installed, plus provider-aws-ec2, and AWS creds in
# ~/.aws/credentials (profile $AWS_PROFILE, default "default"). The aws-creds
# Secret + namespaced ProviderConfig are created automatically in the test ns.
# The pool is hand-curated from live VPC ids so the consumer logic is isolated
# from the discovery layer (see acid-test-source.sh for the Source chain).
#
# Usage: tests/acid-test-consumer.sh   (expects context kind-up-pool)
set -uo pipefail
CTX="${CTX:-kind-up-pool}"
K="kubectl --context $CTX"
AWS_PROFILE="${AWS_PROFILE:-default}"
NS=acidcons
REGION=us-west-1
SG_GVK=securitygroup.ec2.aws.m.upbound.io
RESULTS=/tmp/acid-consumer-results.tsv
: > "$RESULTS"
PASS=0; FAIL=0

log()  { echo "[$(date +%H:%M:%S)] $*"; }
getj() { $K get "$1" "$2" -n "$3" -o jsonpath="$4" 2>/dev/null; }
cond() { $K get "$1" "$2" -n "$3" -o jsonpath="{range .status.conditions[?(@.type==\"$4\")]}{.status}{end}" 2>/dev/null; }
creason() { $K get "$1" "$2" -n "$3" -o jsonpath="{range .status.conditions[?(@.type==\"$4\")]}{.reason}{end}" 2>/dev/null; }
record() {
  printf '%s\t%s\t%s\t%s\t%s\n' "$1" "$2" "$3" "$4" "$5" >> "$RESULTS"
  if [ "$1" = PASS ]; then PASS=$((PASS+1)); else FAIL=$((FAIL+1)); fi
  log "$1 | $2 | $3"
}
assert_eq()       { if [ "$3" = "$4" ]; then record PASS "$1" "$2" "$3" "$4"; else record FAIL "$1" "$2" "$3" "$4"; fi; }
assert_ne()       { if [ -n "$3" ] && [ "$3" != "$4" ]; then record PASS "$1" "$2" "!= $4" "$3"; else record FAIL "$1" "$2" "!= $4" "$3"; fi; }
assert_contains() { case "$4" in *"$3"*) record PASS "$1" "$2" "contains:$3" "$4";; *) record FAIL "$1" "$2" "contains:$3" "$4";; esac; }

# poll until `eval $1` == $2, up to $3 sec
wait_eq() { local f="$1" exp="$2" to="$3" t=0 cur; while :; do cur="$(eval "$f")"; [ "$cur" = "$exp" ] && return 0; [ "$t" -ge "$to" ] && { echo "last=$cur"; return 1; }; sleep 3; t=$((t+3)); done; }
# poll until `eval $1` is non-empty, up to $2 sec
wait_set() { local f="$1" to="$2" t=0 cur; while :; do cur="$(eval "$f")"; [ -n "$cur" ] && return 0; [ "$t" -ge "$to" ] && return 1; sleep 3; t=$((t+3)); done; }

# Nudge every hop of the chain (pool ledger -> request grant -> consumer reads it).
settle() {
  $K annotate resourcepool --all -n "$NS" acid.test/poke="$(date +%s%N)" --overwrite >/dev/null 2>&1
  $K annotate pooledsecuritygroup --all -n "$NS" acid.test/poke="$(date +%s%N)" --overwrite >/dev/null 2>&1
  sleep 6
  $K annotate resourcerequest --all -n "$NS" acid.test/poke="$(date +%s%N)" --overwrite >/dev/null 2>&1
  sleep 6
}

mkpool() { # name ns flow-list (e.g. "[vpc-a, vpc-b]" or "[]")
  { echo "apiVersion: example.upbound.io/v1alpha1"
    echo "kind: ResourcePool"
    echo "metadata: {name: $1, namespace: $2}"
    echo "spec: {inventory: $3}"
  } | $K apply -f - >/dev/null 2>&1
}
mkconsumer() { # name ns poolRef
  { echo "apiVersion: example.upbound.io/v1alpha1"
    echo "kind: PooledSecurityGroup"
    echo "metadata: {name: $1, namespace: $2}"
    echo "spec: {poolRef: $3, region: $REGION, providerConfigName: default, description: \"acid $1\"}"
  } | $K apply -f - >/dev/null 2>&1
}

aws_vpcs() { AWS_PROFILE="$AWS_PROFILE" aws ec2 describe-vpcs --region "$REGION" --query 'Vpcs[].VpcId' --output text 2>/dev/null | tr '\t' '\n' | grep . ; }
sg_vpc_in_aws() { AWS_PROFILE="$AWS_PROFILE" aws ec2 describe-security-groups --region "$REGION" --group-ids "$1" --query 'SecurityGroups[0].VpcId' --output text 2>/dev/null; }
sg_gone_in_aws() { AWS_PROFILE="$AWS_PROFILE" aws ec2 describe-security-groups --region "$REGION" --group-ids "$1" 2>&1 | grep -q "InvalidGroup.NotFound" && echo gone || echo present; }

cleanup() {
  # delete consumers first so their SecurityGroups cascade out of AWS before ns teardown
  $K delete pooledsecuritygroup --all -n "$NS" --wait=true >/dev/null 2>&1
  $K delete resourcerequest --all -n "$NS" --wait=true >/dev/null 2>&1
  $K delete resourcepool --all -n "$NS" --wait=true >/dev/null 2>&1
}

# ----------------------------------------------------------------------------
# Preflight
$K get crd pooledsecuritygroups.example.upbound.io >/dev/null 2>&1 || { log "FATAL: PooledSecurityGroup CRD not installed (install examples/consumer)"; exit 1; }
$K get crd securitygroups.ec2.aws.m.upbound.io     >/dev/null 2>&1 || { log "FATAL: provider-aws-ec2 (namespaced) not installed"; exit 1; }

log "ensuring namespace + aws-creds Secret + namespaced ProviderConfig"
$K create namespace "$NS" --dry-run=client -o yaml | $K apply -f - >/dev/null 2>&1
$K delete secret aws-creds -n "$NS" >/dev/null 2>&1
$K create secret generic aws-creds -n "$NS" --from-file=credentials="$HOME/.aws/credentials" >/dev/null 2>&1
{ echo "apiVersion: aws.m.upbound.io/v1beta1"
  echo "kind: ProviderConfig"
  echo "metadata: {name: default, namespace: $NS}"
  echo "spec: {credentials: {source: Secret, secretRef: {namespace: $NS, name: aws-creds, key: credentials}}}"
} | $K apply -f - >/dev/null 2>&1
cleanup

VPCS=()
while IFS= read -r _line; do [ -n "$_line" ] && VPCS+=("$_line"); done < <(aws_vpcs)
log "live AWS truth ($REGION): ${#VPCS[@]} VPC(s)"
[ "${#VPCS[@]}" -ge 1 ] || { log "FATAL: need >=1 VPC in $REGION"; exit 1; }
POOL_LIST="[${VPCS[0]}$([ "${#VPCS[@]}" -ge 2 ] && echo ", ${VPCS[1]}")]"  # 1-2 real VPCs
log "hand-curated pool inventory: $POOL_LIST"

# === Group A — bind chain (consumer -> request -> grant) ===
log "== Group A: bind chain =="
mkpool consumer-pool "$NS" "$POOL_LIST"
mkconsumer c-bound "$NS" consumer-pool
wait_eq "getj pooledsecuritygroup c-bound $NS '{.status.phase}'" "Bound" 90 >/dev/null \
  || { settle; wait_eq "getj pooledsecuritygroup c-bound $NS '{.status.phase}'" "Bound" 120 >/dev/null; }
GV="$(getj pooledsecuritygroup c-bound "$NS" '{.status.grantedVpc}')"
RG="$(getj resourcerequest c-bound "$NS" '{.status.granted}')"
assert_eq      A1 "consumer composes a ResourceRequest of the same name" "c-bound" "$(getj resourcerequest c-bound "$NS" '{.metadata.name}')"
assert_eq      A2 "the ResourceRequest is Granted from the pool" "Granted" "$(getj resourcerequest c-bound "$NS" '{.status.phase}')"
assert_eq      A3 "PooledSecurityGroup phase is Bound" "Bound" "$(getj pooledsecuritygroup c-bound "$NS" '{.status.phase}')"
assert_eq      A4 "status.grantedVpc matches the request's grant" "$RG" "$GV"
assert_contains A5 "grantedVpc is a member of the pool inventory" "$GV" "$POOL_LIST"
assert_eq      A6 "Bound condition True (reason VpcGranted)" "True|VpcGranted" "$(cond pooledsecuritygroup c-bound "$NS" Bound)|$(creason pooledsecuritygroup c-bound "$NS" Bound)"
assert_eq      A7 "child ResourceRequest owned by the consumer (cascade)" "PooledSecurityGroup/c-bound" "$(getj resourcerequest c-bound "$NS" '{.metadata.ownerReferences[0].kind}/{.metadata.ownerReferences[0].name}')"

# === Group B — SecurityGroup placed in the granted VPC (live AWS) ===
log "== Group B: SecurityGroup in the granted VPC (live AWS) =="
wait_set "getj $SG_GVK c-bound $NS '{.status.atProvider.id}'" 60 >/dev/null
wait_eq  "cond $SG_GVK c-bound $NS Ready" "True" 180 >/dev/null
SGID="$(getj $SG_GVK c-bound "$NS" '{.status.atProvider.id}')"
assert_eq       B1 "consumer composes a SecurityGroup of the same name" "c-bound" "$(getj $SG_GVK c-bound "$NS" '{.metadata.name}')"
assert_eq       B2 "SecurityGroup.forProvider.vpcId == the granted VPC" "$GV" "$(getj $SG_GVK c-bound "$NS" '{.spec.forProvider.vpcId}')"
assert_eq       B3 "SecurityGroup is Ready with an external id" "True" "$(cond $SG_GVK c-bound "$NS" Ready)"
wait_eq "getj pooledsecuritygroup c-bound $NS '{.status.securityGroupId}'" "$SGID" 60 >/dev/null
assert_eq       B4 "status.securityGroupId propagated to the consumer" "$SGID" "$(getj pooledsecuritygroup c-bound "$NS" '{.status.securityGroupId}')"
assert_eq       B5 "AWS truth: the SG exists in the granted VPC" "$GV" "$(sg_vpc_in_aws "$SGID")"
assert_eq       B6 "SecurityGroup owned by the consumer (cascade)" "PooledSecurityGroup/c-bound" "$(getj $SG_GVK c-bound "$NS" '{.metadata.ownerReferences[0].kind}/{.metadata.ownerReferences[0].name}')"

# === Group C — pending when the pool has no capacity ===
log "== Group C: pending on an empty pool (no grant, no SG) =="
mkpool empty-pool "$NS" "[]"
mkconsumer c-pending "$NS" empty-pool
settle
wait_eq "getj pooledsecuritygroup c-pending $NS '{.status.phase}'" "Pending" 90 >/dev/null
assert_eq C1 "PooledSecurityGroup stays Pending without a grant" "Pending" "$(getj pooledsecuritygroup c-pending "$NS" '{.status.phase}')"
assert_eq C2 "Bound condition False (reason AwaitingGrant)" "False|AwaitingGrant" "$(cond pooledsecuritygroup c-pending "$NS" Bound)|$(creason pooledsecuritygroup c-pending "$NS" Bound)"
assert_eq C3 "no SecurityGroup composed while pending" "gone" "$($K get $SG_GVK c-pending -n "$NS" >/dev/null 2>&1 && echo present || echo gone)"

# === Group D — cascade release on delete ===
log "== Group D: cascade release (delete consumer -> SG gone, VPC released) =="
# non-blocking delete so cascade runs in the background (ownerRef GC deletes the
# composed SecurityGroup -> provider calls AWS DeleteSecurityGroup). The MR's
# finalizer is only cleared AFTER the AWS delete succeeds, so "SG MR gone" is the
# authoritative signal that the resource left AWS. Poke the terminating MR to push
# the provider's delete/confirm loop (its unaided reconcile cadence is slow here).
$K delete pooledsecuritygroup c-bound -n "$NS" --wait=false >/dev/null 2>&1
_t=0
while $K get $SG_GVK c-bound -n "$NS" >/dev/null 2>&1; do
  $K annotate $SG_GVK c-bound -n "$NS" acid.test/poke="$(date +%s%N)" --overwrite >/dev/null 2>&1
  [ "$_t" -ge 360 ] && break
  sleep 6; _t=$((_t+6))
done
# NB: the MR finalizer clearing is the authoritative proof the SG left AWS — upjet
# only removes it after terraform confirms the DeleteSecurityGroup. (We don't poll
# `describe-security-groups` here: its read-after-delete path is eventually
# consistent and can keep echoing a just-deleted SG for minutes.)
assert_eq D1 "deleting the consumer deprovisions the SG (MR finalizer clears after AWS delete)" "gone" "$($K get $SG_GVK c-bound -n "$NS" >/dev/null 2>&1 && echo present || echo gone)"
assert_eq D2 "the composed ResourceRequest is garbage-collected" "gone" "$($K get resourcerequest c-bound -n "$NS" >/dev/null 2>&1 && echo present || echo gone)"
settle
wait_eq "getj resourcepool consumer-pool $NS '{.status.used}'" "0" 90 >/dev/null
assert_eq D3 "the pool releases the VPC back (used -> 0)" "0" "$(getj resourcepool consumer-pool "$NS" '{.status.used}')"

# ----------------------------------------------------------------------------
cleanup
log "================================================"
log "RESULT: $PASS passed, $FAIL failed  (raw: $RESULTS)"
[ "$FAIL" -eq 0 ]
