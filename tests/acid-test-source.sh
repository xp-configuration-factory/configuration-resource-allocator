#!/usr/bin/env bash
# Acid test for the AWSResourcePoolSource discovery layer.
# Drives a battery of edge-case scenarios against a live control plane AND live
# AWS (read-only EC2 DescribeVpcs via function-aws-query), recording PASS/FAIL
# with observed values. Reconciles are forced via an annotation poke so the
# *logic* is tested deterministically (the system also self-heals on its own).
#
# Requires: kube context kind-up-pool with the package installed, and AWS creds
# in ~/.aws/credentials (profile $AWS_PROFILE, default "default"). The aws-creds
# Secret is (re)created from those creds automatically.
#
# Usage: tests/acid-test-source.sh   (expects context kind-up-pool)
set -uo pipefail
CTX="${CTX:-kind-up-pool}"
K="kubectl --context $CTX"
AWS_PROFILE="${AWS_PROFILE:-default}"
NS=acidsrc
REGION=us-west-1          # where the live VPCs are
EMPTY_REGION=eu-central-1 # a region with no VPCs (drift / empty scenarios)
TYPE="AWS::EC2::VPC"
RESULTS=/tmp/acid-source-results.tsv
: > "$RESULTS"
PASS=0; FAIL=0

log()  { echo "[$(date +%H:%M:%S)] $*"; }
getj() { $K get "$1" "$2" -n "$3" -o jsonpath="$4" 2>/dev/null; }
cond() { # kind name ns type -> status of that condition
  $K get "$1" "$2" -n "$3" -o jsonpath="{range .status.conditions[?(@.type==\"$4\")]}{.status}{end}" 2>/dev/null
}
record() { # status id desc expected observed
  printf '%s\t%s\t%s\t%s\t%s\n' "$1" "$2" "$3" "$4" "$5" >> "$RESULTS"
  if [ "$1" = PASS ]; then PASS=$((PASS+1)); else FAIL=$((FAIL+1)); fi
  log "$1 | $2 | $3"
}
assert_eq()       { if [ "$3" = "$4" ]; then record PASS "$1" "$2" "$3" "$4"; else record FAIL "$1" "$2" "$3" "$4"; fi; }
assert_contains() { case "$4" in *"$3"*) record PASS "$1" "$2" "contains:$3" "$4";; *) record FAIL "$1" "$2" "contains:$3" "$4";; esac; }

# poll until `eval $1` == $2, up to $3 sec
wait_eq() { local f="$1" exp="$2" to="$3" t=0 cur; while :; do cur="$(eval "$f")"; [ "$cur" = "$exp" ] && return 0; [ "$t" -ge "$to" ] && { echo "last=$cur"; return 1; }; sleep 3; t=$((t+3)); done; }
# poll until `eval $1` is non-empty, up to $2 sec
wait_set() { local f="$1" to="$2" t=0 cur; while :; do cur="$(eval "$f")"; [ -n "$cur" ] && return 0; [ "$t" -ge "$to" ] && return 1; sleep 3; t=$((t+3)); done; }

poke_src() { $K annotate awsresourcepoolsource "$1" -n "$2" acid.test/poke="$(date +%s%N)" --overwrite >/dev/null 2>&1; }
poke_req() { $K annotate resourcerequest "$1" -n "$2" acid.test/poke="$(date +%s%N)" --overwrite >/dev/null 2>&1; }

mksrc() { # name ns region itemField hydrate
  local name="$1" ns="$2" region="$3" field="${4:-identifier}" hydrate="${5:-false}"
  { echo "apiVersion: example.upbound.io/v1alpha1"
    echo "kind: AWSResourcePoolSource"
    echo "metadata: {name: $name, namespace: $ns}"
    echo "spec:"
    echo "  region: $region"
    echo "  parameters: {typeName: \"$TYPE\", hydrate: \"$hydrate\"}"
    echo "  itemField: $field"
  } | $K apply -f - >/dev/null 2>&1
}
mkreq() { # name ns poolRef
  { echo "apiVersion: example.upbound.io/v1alpha1"
    echo "kind: ResourceRequest"
    echo "metadata: {name: $1, namespace: $2, labels: {poolRef: $3}}"
    echo "spec: {}"
  } | $K apply -f - >/dev/null 2>&1
}

# sorted comma-joined inventory of a pool / discovered set from AWS
pool_inv() { $K get resourcepool "$1" -n "$2" -o jsonpath='{.spec.inventory}' 2>/dev/null | tr -d '[]" ' | tr ',' '\n' | grep -c . ; }
pool_inv_csv() { $K get resourcepool "$1" -n "$2" -o jsonpath='{.spec.inventory}' 2>/dev/null | tr -d '[]" ' | tr ',' '\n' | sort | paste -sd, - ; }
aws_vpcs_csv() { AWS_PROFILE="$AWS_PROFILE" aws ec2 describe-vpcs --region "$REGION" --query 'Vpcs[].VpcId' --output text 2>/dev/null | tr '\t' '\n' | sort | paste -sd, - ; }

# Two-hop settle: poke source (re-query + recompose pool), then poke requests so
# they read the freshly-written pool ledger.
settle() {
  $K annotate awsresourcepoolsource --all -n "$NS" acid.test/poke="$(date +%s%N)" --overwrite >/dev/null 2>&1
  sleep 8
  $K annotate resourcerequest --all -n "$NS" acid.test/poke="$(date +%s%N)" --overwrite >/dev/null 2>&1
  sleep 8
}

cleanup() { $K delete awsresourcepoolsource --all -n "$NS" --wait=true >/dev/null 2>&1; $K delete resourcerequest --all -n "$NS" --wait=true >/dev/null 2>&1; }

# ----------------------------------------------------------------------------
log "ensuring namespace + aws-creds secret"
$K create namespace "$NS" --dry-run=client -o yaml | $K apply -f - >/dev/null 2>&1
python3 - "$AWS_PROFILE" <<'PY' | $K apply -f - >/dev/null 2>&1
import base64, configparser, os, sys
c = configparser.ConfigParser(); c.read(os.path.expanduser("~/.aws/credentials"))
d = c[sys.argv[1]]
ini = f"[default]\naws_access_key_id = {d['aws_access_key_id']}\naws_secret_access_key = {d['aws_secret_access_key']}\n"
print(f"apiVersion: v1\nkind: Secret\nmetadata: {{name: aws-creds, namespace: crossplane-system}}\ntype: Opaque\ndata: {{credentials: {base64.b64encode(ini.encode()).decode()}}}")
PY
cleanup

AWS_CSV="$(aws_vpcs_csv)"; AWS_N="$(echo "$AWS_CSV" | tr ',' '\n' | grep -c .)"
log "live AWS truth ($REGION): $AWS_N VPC(s)"
[ "$AWS_N" -ge 2 ] || { log "FATAL: need >=2 VPCs in $REGION for the allocation scenarios"; exit 1; }

# === Group A — discovery & composition ===
log "== Group A: discovery & composition =="
mksrc src-a "$NS" "$REGION"
wait_set "getj awsresourcepoolsource src-a $NS '{.status.poolRef}'" 150 >/dev/null
wait_set "getj resourcepool src-a $NS '{.metadata.name}'" 60 >/dev/null
assert_eq A1 "source composes a ResourcePool of the same name" "src-a" "$(getj resourcepool src-a "$NS" '{.metadata.name}')"
assert_eq A2 "child pool in the source namespace" "$NS" "$(getj resourcepool src-a "$NS" '{.metadata.namespace}')"
assert_eq A3 "child pool owned by the source (cascade)" "AWSResourcePoolSource/src-a" "$(getj resourcepool src-a "$NS" '{.metadata.ownerReferences[0].kind}/{.metadata.ownerReferences[0].name}')"
wait_eq "pool_inv_csv src-a $NS" "$AWS_CSV" 150 >/dev/null
assert_eq A4 "pool inventory matches live AWS VPC set exactly" "$AWS_CSV" "$(pool_inv_csv src-a "$NS")"
assert_eq A5 "source inventoryCount equals live VPC count" "$AWS_N" "$(getj awsresourcepoolsource src-a "$NS" '{.status.inventoryCount}')"
assert_eq A6 "source poolRef equals its own name" "src-a" "$(getj awsresourcepoolsource src-a "$NS" '{.status.poolRef}')"
assert_eq A7 "Drifted=False when in sync" "False" "$(cond awsresourcepoolsource src-a "$NS" Drifted)"

# === Group B — allocation chain (source -> pool -> requests) ===
log "== Group B: allocation chain =="
mkreq r1 "$NS" src-a
mkreq r2 "$NS" src-a
settle
wait_eq "getj resourcerequest r1 $NS '{.status.phase}'" "Granted" 90 >/dev/null
# wait for BOTH to converge before comparing (pool->ledger->request is 2-hop);
# re-poke once if r2 hasn't read its grant yet
wait_eq "getj resourcerequest r2 $NS '{.status.phase}'" "Granted" 30 >/dev/null || { settle; wait_eq "getj resourcerequest r2 $NS '{.status.phase}'" "Granted" 60 >/dev/null; }
G1="$(getj resourcerequest r1 "$NS" '{.status.granted}')"
G2="$(getj resourcerequest r2 "$NS" '{.status.granted}')"
assert_eq B1 "request r1 Granted from the discovered pool" "Granted" "$(getj resourcerequest r1 "$NS" '{.status.phase}')"
assert_contains B2 "r1's granted item is in pool inventory" "$G1" "$(pool_inv_csv src-a "$NS")"
if [ -n "$G1" ] && [ -n "$G2" ] && [ "$G1" != "$G2" ]; then record PASS B3 "two requests get distinct VPCs" "$G1 != $G2" "ok"; else record FAIL B3 "two requests get distinct VPCs" "distinct" "$G1 / $G2"; fi

# === Group C — protect-grants drift ===
log "== Group C: protect-grants drift (granted VPC vanishes from query) =="
$K patch awsresourcepoolsource src-a -n "$NS" --type=merge -p "{\"spec\":{\"region\":\"$EMPTY_REGION\"}}" >/dev/null 2>&1
poke_src src-a "$NS"
wait_eq "cond awsresourcepoolsource src-a $NS Drifted" "True" 150 >/dev/null
assert_eq      C1 "Drifted=True when a granted item leaves the query" "True" "$(cond awsresourcepoolsource src-a "$NS" Drifted)"
assert_contains C2 "status.drifted lists the granted-but-vanished item" "$G1" "$(getj awsresourcepoolsource src-a "$NS" '{.status.drifted}')"
assert_contains C3 "pool inventory still retains the granted item (protected)" "$G1" "$(pool_inv_csv src-a "$NS")"
settle
assert_eq      C4 "the grant does not flap (request stays Granted)" "Granted|$G1" "$(getj resourcerequest r1 "$NS" '{.status.phase}')|$(getj resourcerequest r1 "$NS" '{.status.granted}')"
# revert
$K patch awsresourcepoolsource src-a -n "$NS" --type=merge -p "{\"spec\":{\"region\":\"$REGION\"}}" >/dev/null 2>&1
poke_src src-a "$NS"
wait_eq "cond awsresourcepoolsource src-a $NS Drifted" "False" 150 >/dev/null
assert_eq C5 "drift clears on revert (Drifted=False, inventory back to full set)" "False|$AWS_CSV" "$(cond awsresourcepoolsource src-a "$NS" Drifted)|$(pool_inv_csv src-a "$NS")"

# === Group D — itemField extraction ===
log "== Group D: itemField extraction =="
mksrc src-d "$NS" "$REGION" properties.VpcId false
wait_set "getj resourcepool src-d $NS '{.metadata.name}'" 90 >/dev/null
wait_eq "pool_inv_csv src-d $NS" "$AWS_CSV" 150 >/dev/null
assert_eq D1 "itemField=properties.VpcId yields the same ID set" "$AWS_CSV" "$(pool_inv_csv src-d "$NS")"

# === Group E — empty discovery ===
log "== Group E: empty discovery =="
mksrc src-e "$NS" "$EMPTY_REGION"
wait_set "getj resourcepool src-e $NS '{.metadata.name}'" 90 >/dev/null
wait_eq "getj awsresourcepoolsource src-e $NS '{.status.inventoryCount}'" "0" 120 >/dev/null
assert_eq E1 "empty region -> inventoryCount 0, no error" "0|False" "$(getj awsresourcepoolsource src-e "$NS" '{.status.inventoryCount}')|$(cond awsresourcepoolsource src-e "$NS" Drifted)"

# === Group F — lifecycle / ownerRef cascade ===
log "== Group F: cascade delete =="
$K delete awsresourcepoolsource src-a -n "$NS" --wait=true >/dev/null 2>&1
wait_eq "$K get resourcepool src-a -n $NS >/dev/null 2>&1 && echo present || echo gone" "gone" 90 >/dev/null
assert_eq F1 "deleting the source GCs its composed ResourcePool" "gone" "$($K get resourcepool src-a -n "$NS" >/dev/null 2>&1 && echo present || echo gone)"

# ----------------------------------------------------------------------------
cleanup
log "================================================"
log "RESULT: $PASS passed, $FAIL failed  (raw: $RESULTS)"
[ "$FAIL" -eq 0 ]
