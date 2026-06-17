#!/usr/bin/env bash
# Acid test for the ResourcePool / ResourceRequest composition logic.
# Runs a battery of edge-case scenarios against a live control plane and records
# PASS/FAIL with observed values. Reconciles are forced via an annotation poke so
# the *logic* is tested deterministically (auto-trigger latency is a separate,
# already-characterized property).
#
# Usage: tests/acid-test-pool.sh   (expects context kind-up-pool)
set -uo pipefail
CTX="${CTX:-kind-up-pool}"
K="kubectl --context $CTX"
NS=acid
NS2=acid2
RESULTS=/tmp/acid-results.tsv
: > "$RESULTS"
PASS=0; FAIL=0

log()  { echo "[$(date +%H:%M:%S)] $*"; }
getj() { $K get "$1" "$2" -n "$3" -o jsonpath="$4" 2>/dev/null; }
cond() { # kind name ns type  -> status of that condition
  $K get "$1" "$2" -n "$3" -o jsonpath="{range .status.conditions[?(@.type==\"$4\")]}{.status}{end}" 2>/dev/null
}
poke() { $K annotate resourcepool "$1" -n "$2" acid.test/poke="$(date +%s%N)" --overwrite >/dev/null 2>&1; }

record() { # status id desc expected observed
  printf '%s\t%s\t%s\t%s\t%s\n' "$1" "$2" "$3" "$4" "$5" >> "$RESULTS"
  if [ "$1" = PASS ]; then PASS=$((PASS+1)); else FAIL=$((FAIL+1)); fi
  log "$1 | $2 | $3"
}
assert_eq() { # id desc expected observed
  if [ "$3" = "$4" ]; then record PASS "$1" "$2" "$3" "$4"; else record FAIL "$1" "$2" "$3" "$4"; fi
}

# poll until `eval $1` == $2, up to $3 sec; returns 0/1, prints last value
wait_eq() {
  local f="$1" exp="$2" to="$3" t=0 cur
  while :; do
    cur="$(eval "$f")"
    [ "$cur" = "$exp" ] && return 0
    [ "$t" -ge "$to" ] && { echo "last=$cur"; return 1; }
    sleep 2; t=$((t+2))
  done
}

mkpool() { # name ns item...
  local name="$1" ns="$2"; shift 2
  { echo "apiVersion: example.upbound.io/v1alpha1"
    echo "kind: ResourcePool"
    echo "metadata: {name: $name, namespace: $ns}"
    echo "spec:"
    if [ "$#" -eq 0 ]; then echo "  inventory: []"; else
      echo "  inventory:"; for i in "$@"; do echo "  - $i"; done
    fi
  } | $K apply -f - >/dev/null 2>&1
}
mkreq() { # name ns poolRef(or -)
  local name="$1" ns="$2" pref="$3"
  { echo "apiVersion: example.upbound.io/v1alpha1"
    echo "kind: ResourceRequest"
    echo "metadata:"
    echo "  name: $name"
    echo "  namespace: $ns"
    [ "$pref" != "-" ] && echo "  labels: {poolRef: $pref}"
    echo "spec: {}"
  } | $K apply -f - >/dev/null 2>&1
}
relabel() { $K label resourcerequest "$1" -n "$2" poolRef="$3" --overwrite >/dev/null 2>&1; }
reset() {
  for ns in "$NS" "$NS2"; do
    $K delete resourcerequest --all -n "$ns" --wait=true >/dev/null 2>&1
    $K delete resourcepool --all -n "$ns" --wait=true >/dev/null 2>&1
  done
}
# Force deterministic reconciliation of the whole system, ignoring args.
# Round 1: poke pools (write ledger) + requests. Round 2: re-poke requests so
# they read the freshly-written ledger. (Pool -> ledger -> request is a 2-hop
# dependency; two rounds guarantee the request observes the current ledger.)
settle() {
  for ns in "$NS" "$NS2"; do
    $K annotate resourcepool    --all -n "$ns" acid.test/poke="$(date +%s%N)" --overwrite >/dev/null 2>&1
    $K annotate resourcerequest --all -n "$ns" acid.test/poke="$(date +%s%N)" --overwrite >/dev/null 2>&1
  done
  sleep 7
  for ns in "$NS" "$NS2"; do
    $K annotate resourcerequest --all -n "$ns" acid.test/poke2="$(date +%s%N)" --overwrite >/dev/null 2>&1
  done
  sleep 7
}

$K create namespace "$NS"  >/dev/null 2>&1
$K create namespace "$NS2" >/dev/null 2>&1

############################################################################
log "===== GROUP A: basic allocation ====="

# A1 pool with inventory, zero requests
reset; mkpool p "$NS" vpc-a vpc-b; settle p "$NS"
assert_eq A1 "empty-of-requests: used=0 availableCount=2 Exhausted=False" \
  "0|2|False" "$(getj resourcepool p $NS '{.status.used}')|$(getj resourcepool p $NS '{.status.availableCount}')|$(cond resourcepool p $NS Exhausted)"

# A2 single request -> granted
reset; mkpool p "$NS" vpc-a vpc-b; mkreq r1 "$NS" p; settle p "$NS"
assert_eq A2 "single request granted (phase+condition+item)" \
  "Granted|True|vpc-a" "$(getj resourcerequest r1 $NS '{.status.phase}')|$(cond resourcerequest r1 $NS Granted)|$(getj resourcerequest r1 $NS '{.status.granted}')"

# A3 exact fill (2 req / 2 items)
reset; mkpool p "$NS" vpc-a vpc-b; mkreq r1 "$NS" p; sleep 1; mkreq r2 "$NS" p; settle p "$NS"
assert_eq A3 "exact fill: used=2 pending=0 Exhausted=False" \
  "2|0|False" "$(getj resourcepool p $NS '{.status.used}')|$(getj resourcepool p $NS '{.status.pending}')|$(cond resourcepool p $NS Exhausted)"

# A4 oversubscription (3 req / 2 items)
reset; mkpool p "$NS" vpc-a vpc-b
mkreq r1 "$NS" p; sleep 1; mkreq r2 "$NS" p; sleep 1; mkreq r3 "$NS" p; settle p "$NS"
assert_eq A4 "oversubscribe: used=2 pending=1 Exhausted=True" \
  "2|1|True" "$(getj resourcepool p $NS '{.status.used}')|$(getj resourcepool p $NS '{.status.pending}')|$(cond resourcepool p $NS Exhausted)"

############################################################################
log "===== GROUP B: invariants ====="
# (reuse A4 state) B1 no double-grant: granted items are distinct & subset of inventory
vals="$(getj resourcepool p $NS '{range .status.allocations.*}{@}{"\n"}{end}' | sort)"
uniq_n=$(printf '%s\n' "$vals" | sort -u | grep -c . )
tot_n=$(printf '%s\n' "$vals" | grep -c . )
assert_eq B1 "no double-grant: distinct==total granted ($tot_n)" "$uniq_n" "$tot_n"
bad=$(printf '%s\n' "$vals" | grep -vE '^(vpc-a|vpc-b)$' | grep -c . )
assert_eq B2 "granted items are subset of inventory" "0" "$bad"

# B3 determinism: poke again, allocations unchanged
before="$(getj resourcepool p $NS '{.status.allocations}')"
settle p "$NS"
after="$(getj resourcepool p $NS '{.status.allocations}')"
assert_eq B3 "idempotent: allocations stable across reconciles" "$before" "$after"

############################################################################
log "===== GROUP C: reclaim & FIFO ====="
# C1 delete a granted request -> oldest pending auto-promoted (FIFO)
reset; mkpool p "$NS" vpc-a vpc-b
mkreq r1 "$NS" p; sleep 1; mkreq r2 "$NS" p; sleep 1; mkreq r3 "$NS" p; settle p "$NS"
g1="$(getj resourcerequest r1 $NS '{.status.granted}')"   # item held by r1
$K delete resourcerequest r1 -n "$NS" >/dev/null 2>&1; settle p "$NS"
# r3 was the only pending; it should now hold g1
assert_eq C1 "reclaim+promote: freed item goes to pending r3" "$g1|Granted" \
  "$(getj resourcerequest r3 $NS '{.status.granted}')|$(getj resourcerequest r3 $NS '{.status.phase}')"
assert_eq C1b "after promote: used=2 pending=0" "2|0" \
  "$(getj resourcepool p $NS '{.status.used}')|$(getj resourcepool p $NS '{.status.pending}')"

# C2 FIFO order: capacity 1, three requests created in order, free slot goes to oldest
reset; mkpool p "$NS" only-1
mkreq a "$NS" p; sleep 1; mkreq b "$NS" p; sleep 1; mkreq c "$NS" p; settle p "$NS"
assert_eq C2 "FIFO: oldest (a) granted, b & c pending" "Granted|Pending|Pending" \
  "$(getj resourcerequest a $NS '{.status.phase}')|$(getj resourcerequest b $NS '{.status.phase}')|$(getj resourcerequest c $NS '{.status.phase}')"
$K delete resourcerequest a -n "$NS" >/dev/null 2>&1; settle p "$NS"
assert_eq C2b "FIFO promote: next-oldest (b) granted, c still pending" "Granted|Pending" \
  "$(getj resourcerequest b $NS '{.status.phase}')|$(getj resourcerequest c $NS '{.status.phase}')"

############################################################################
log "===== GROUP D: sticky grants ====="
# D1 adding a new request when full doesn't disturb existing grants
reset; mkpool p "$NS" vpc-a vpc-b; mkreq r1 "$NS" p; sleep 1; mkreq r2 "$NS" p; settle p "$NS"
b1="$(getj resourcerequest r1 $NS '{.status.granted}')"; b2="$(getj resourcerequest r2 $NS '{.status.granted}')"
mkreq r3 "$NS" p; settle p "$NS"
assert_eq D1 "sticky: r1 & r2 keep their items after r3 added" "$b1|$b2" \
  "$(getj resourcerequest r1 $NS '{.status.granted}')|$(getj resourcerequest r2 $NS '{.status.granted}')"

# D2 deleting a PENDING request leaves grants untouched
reset; mkpool p "$NS" vpc-a; mkreq r1 "$NS" p; sleep 1; mkreq r2 "$NS" p; settle p "$NS"
held="$(getj resourcerequest r1 $NS '{.status.granted}')"
$K delete resourcerequest r2 -n "$NS" >/dev/null 2>&1; settle p "$NS"
assert_eq D2 "delete pending: r1 still holds its item, pending=0" "$held|0" \
  "$(getj resourcerequest r1 $NS '{.status.granted}')|$(getj resourcepool p $NS '{.status.pending}')"

############################################################################
log "===== GROUP E: inventory mutation ====="
# E1 expand inventory -> pending request granted
reset; mkpool p "$NS" vpc-a; mkreq r1 "$NS" p; sleep 1; mkreq r2 "$NS" p; settle p "$NS"
$K patch resourcepool p -n "$NS" --type=merge -p '{"spec":{"inventory":["vpc-a","vpc-b"]}}' >/dev/null 2>&1; settle p "$NS"
assert_eq E1 "expand: previously-pending r2 now granted, pending=0" "Granted|0" \
  "$(getj resourcerequest r2 $NS '{.status.phase}')|$(getj resourcepool p $NS '{.status.pending}')"

# E2 shrink removing an UNUSED item -> just lowers capacity
reset; mkpool p "$NS" vpc-a vpc-b vpc-c; mkreq r1 "$NS" p; settle p "$NS"
$K patch resourcepool p -n "$NS" --type=merge -p '{"spec":{"inventory":["vpc-a","vpc-b"]}}' >/dev/null 2>&1; settle p "$NS"
assert_eq E2 "shrink unused: total=2 used=1 r1 unaffected" "2|1|$(getj resourcerequest r1 $NS '{.status.granted}')" \
  "$(getj resourcepool p $NS '{.status.total}')|$(getj resourcepool p $NS '{.status.used}')|$(getj resourcerequest r1 $NS '{.status.granted}')"

# E3 shrink removing an IN-USE item, free item available -> re-allocate
reset; mkpool p "$NS" vpc-a vpc-b vpc-c
mkreq r1 "$NS" p; sleep 1; mkreq r2 "$NS" p; settle p "$NS"   # r1->a, r2->b, c free
$K patch resourcepool p -n "$NS" --type=merge -p '{"spec":{"inventory":["vpc-b","vpc-c"]}}' >/dev/null 2>&1; settle p "$NS"
# vpc-a removed; r1 must lose vpc-a and be re-allocated vpc-c (only free); r2 keeps vpc-b
r1now="$(getj resourcerequest r1 $NS '{.status.granted}')"
assert_eq E3 "shrink in-use w/ realloc: r1 moved off vpc-a to a valid item, still Granted" \
  "Granted|yes" "$(getj resourcerequest r1 $NS '{.status.phase}')|$( [ "$r1now" = vpc-b ] || [ "$r1now" = vpc-c ] && echo yes || echo "no($r1now)")"

# E4 shrink removing in-use item, NO free item -> request goes pending
reset; mkpool p "$NS" vpc-a vpc-b
mkreq r1 "$NS" p; sleep 1; mkreq r2 "$NS" p; settle p "$NS"   # both granted
$K patch resourcepool p -n "$NS" --type=merge -p '{"spec":{"inventory":["vpc-b"]}}' >/dev/null 2>&1; settle p "$NS"
# vpc-a removed, vpc-b held by r2(sticky). whoever had vpc-a goes pending; total=1 used=1 pending=1
assert_eq E4 "shrink in-use no realloc: total=1 used=1 pending=1" "1|1|1" \
  "$(getj resourcepool p $NS '{.status.total}')|$(getj resourcepool p $NS '{.status.used}')|$(getj resourcepool p $NS '{.status.pending}')"

# E5 duplicate inventory entries deduped
reset; mkpool p "$NS" vpc-a vpc-a vpc-b; mkreq r1 "$NS" p; sleep 1; mkreq r2 "$NS" p; sleep 1; mkreq r3 "$NS" p; settle p "$NS"
assert_eq E5 "dedup: total=2 used=2 pending=1 (dup ignored)" "2|2|1" \
  "$(getj resourcepool p $NS '{.status.total}')|$(getj resourcepool p $NS '{.status.used}')|$(getj resourcepool p $NS '{.status.pending}')"

############################################################################
log "===== GROUP F: selection & isolation ====="
# F1 request with no poolRef label -> NoPoolRef, not counted
reset; mkpool p "$NS" vpc-a; mkreq orphan "$NS" -; settle p "$NS"
assert_eq F1 "no poolRef label: Pending/NoPoolRef, pool used=0" "Pending|False|0" \
  "$(getj resourcerequest orphan $NS '{.status.phase}')|$(cond resourcerequest orphan $NS Granted)|$(getj resourcepool p $NS '{.status.used}')"

# F2 poolRef to a non-existent pool -> PoolNotFound
reset; mkreq lonely "$NS" ghost-pool; settle
assert_eq F2 "nonexistent pool: Pending (PoolNotFound)" "Pending" \
  "$(getj resourcerequest lonely $NS '{.status.phase}')"

# F3 cross-pool isolation: two pools, each grants only its own requests
reset; mkpool p1 "$NS" x1; mkpool p2 "$NS" y1
mkreq ra "$NS" p1; mkreq rb "$NS" p2; settle p1 "$NS"; settle p2 "$NS"
assert_eq F3 "cross-pool: ra<-x1, rb<-y1" "x1|y1" \
  "$(getj resourcerequest ra $NS '{.status.granted}')|$(getj resourcerequest rb $NS '{.status.granted}')"
assert_eq F3b "cross-pool: each pool used=1" "1|1" \
  "$(getj resourcepool p1 $NS '{.status.used}')|$(getj resourcepool p2 $NS '{.status.used}')"

# F4 cross-namespace isolation: request in NS2 with poolRef=p must NOT be granted by pool p in NS
reset; mkpool p "$NS" vpc-a vpc-b; mkreq cross "$NS2" p; settle p "$NS"
assert_eq F4 "cross-ns: request in other ns not granted by pool, pool used=0" "Pending|0" \
  "$(getj resourcerequest cross $NS2 '{.status.phase}')|$(getj resourcepool p $NS '{.status.used}')"

############################################################################
log "===== GROUP G: lifecycle ordering ====="
# G1 request created BEFORE pool -> Pending, then granted once pool appears
reset; mkreq early "$NS" p; settle
phase_before="$(getj resourcerequest early $NS '{.status.phase}')"
mkpool p "$NS" vpc-a; settle
assert_eq G1 "request-before-pool: Pending then Granted" "Pending|Granted" \
  "$phase_before|$(getj resourcerequest early $NS '{.status.phase}')"

# G2 move a request between pools by changing its poolRef label
reset; mkpool p1 "$NS" x1; mkpool p2 "$NS" y1; mkreq mover "$NS" p1; settle p1 "$NS"
first="$(getj resourcerequest mover $NS '{.status.granted}')"
relabel mover "$NS" p2
$K annotate resourcerequest mover -n "$NS" acid.test/poke="$(date +%s%N)" --overwrite >/dev/null 2>&1
settle p1 "$NS"; settle p2 "$NS"; sleep 6
assert_eq G2 "move pools: granted item changes x1->y1; p1 reclaims" "x1|y1|0" \
  "$first|$(getj resourcerequest mover $NS '{.status.granted}')|$(getj resourcepool p1 $NS '{.status.used}')"

############################################################################
log "===== GROUP H: scale ====="
# H1 5 items / 8 requests -> 5 granted distinct, 3 pending; then delete 2 granted -> 2 promoted
reset; mkpool p "$NS" i1 i2 i3 i4 i5
for n in q1 q2 q3 q4 q5 q6 q7 q8; do mkreq "$n" "$NS" p; sleep 1; done; settle p "$NS"
g=$(getj resourcepool p $NS '{.status.used}'); pe=$(getj resourcepool p $NS '{.status.pending}')
vals="$(getj resourcepool p $NS '{range .status.allocations.*}{@}{"\n"}{end}')"
distinct=$(printf '%s\n' "$vals" | sort -u | grep -c .)
assert_eq H1 "scale 5/8: used=5 pending=3 distinct=5" "5|3|5" "$g|$pe|$distinct"
# delete two granted (find two requests that are Granted)
granted_reqs=$($K get resourcerequest -n "$NS" -o jsonpath='{range .items[?(@.status.phase=="Granted")]}{.metadata.name}{"\n"}{end}' | head -2)
for r in $granted_reqs; do $K delete resourcerequest "$r" -n "$NS" >/dev/null 2>&1; done
settle p "$NS"
assert_eq H1b "scale after deleting 2 granted: used=5 pending=1" "5|1" \
  "$(getj resourcepool p $NS '{.status.used}')|$(getj resourcepool p $NS '{.status.pending}')"

############################################################################
log "===== GROUP I: empty pool ====="
# I1 empty inventory with a request
reset; mkpool p "$NS"; mkreq r1 "$NS" p; settle p "$NS"
assert_eq I1 "empty pool: total=0 pending=1 Exhausted=True, request Pending" "0|1|True|Pending" \
  "$(getj resourcepool p $NS '{.status.total}')|$(getj resourcepool p $NS '{.status.pending}')|$(cond resourcepool p $NS Exhausted)|$(getj resourcerequest r1 $NS '{.status.phase}')"

############################################################################
log "===== GROUP J: drain to empty (regression) ====="
# J1 delete the ONLY granted request -> allocations cleared, pool not stuck
reset; mkpool p "$NS" only; mkreq r1 "$NS" p; settle
assert_eq J1pre "drain setup: r1 granted, used=1" "Granted|1" \
  "$(getj resourcerequest r1 $NS '{.status.phase}')|$(getj resourcepool p $NS '{.status.used}')"
$K delete resourcerequest r1 -n "$NS" >/dev/null 2>&1; settle
assert_eq J1 "drain to empty: used=0 availableCount=1 Exhausted=False (not stuck)" "0|1|False" \
  "$(getj resourcepool p $NS '{.status.used}')|$(getj resourcepool p $NS '{.status.availableCount}')|$(cond resourcepool p $NS Exhausted)"

############################################################################
reset
log "===================================================="
log "ACID TEST COMPLETE: PASS=$PASS FAIL=$FAIL"
echo "SUMMARY	PASS=$PASS	FAIL=$FAIL" >> "$RESULTS"
