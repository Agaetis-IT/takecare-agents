#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Checks hack/chart-digests.sh on copies of the three charts' values (no
# registry, no helm): the own images it reads from the charts are the ones
# the Makefile builds and the release workflow pushes and signs; every key
# gets its image's digest and nothing else changes; and each refusal (a
# malformed digest, an image listed twice, a key without a pushed image, a
# pushed image no chart names, a digest already written, a block it cannot
# read, a file without the block) leaves every file as it was. The package
# check fails on a package whose values lack a digest or hold another one.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
failed=0
check() { # NAME CONDITION...
  if "${@:2}"; then echo "PASS  $1"; else echo "FAIL  $1"; failed=1; fi
}

charts=(takecare-crds takecare takecare-cluster)
fresh() { # copies the three charts' values into $tmp/work
  rm -rf "$tmp/work"
  for c in "${charts[@]}"; do
    mkdir -p "$tmp/work/$c"
    cp "charts/$c/values.yaml" "$tmp/work/$c/values.yaml"
  done
}
files() { for c in "${charts[@]}"; do echo "$tmp/work/$c/values.yaml"; done; }
# shellcheck disable=SC2329 # invoked through check
untouched() { for c in "${charts[@]}"; do cmp -s "charts/$c/values.yaml" "$tmp/work/$c/values.yaml" || return 1; done; }
# A digest made at run time from the image's name: 64 hex, never a literal.
digest() { echo "sha256:$(printf '%s' "$1" | shasum -a 256 | cut -d' ' -f1)"; }

run() { # ARGS...: runs the script, leaves rc and $tmp/out, $tmp/err
  set +e
  hack/chart-digests.sh "$@" >"$tmp/out" 2>"$tmp/err"
  rc=$?
  set -e
}

# The list: one place, the charts' values; the same nine everywhere else.
names="$(hack/chart-digests.sh names charts/takecare-crds/values.yaml charts/takecare/values.yaml charts/takecare-cluster/values.yaml)"
check "the charts name nine own images" test "$(wc -l <<<"$names" | tr -d ' ')" = 9
built="$(grep -E '^	docker buildx build ' Makefile | grep -oE 'COMPONENT=[a-z-]+' | sed 's/^COMPONENT=/takecare-agents-/' | sort)"
check "they are the images make docker-buildx builds" test "$names" = "$built"
loops="$(grep -oE 'for image in [a-z -]+;' .github/workflows/release.yaml)"
check "the release workflow lists its images twice (absent before the push, digests after)" \
  test "$(wc -l <<<"$loops" | tr -d ' ')" = 2
while read -r loop; do
  listed="$(sed -E 's/^for image in //; s/;$//' <<<"$loop" | tr ' ' '\n' | sed 's/^/takecare-agents-/' | sort)"
  check "they are the images the release workflow pushes: ${loop:0:40}…" test "$names" = "$listed"
done <<<"$loops"
signed="$(grep -oE 'takecare-agents-[a-z-]+' <<<"$(grep -E '^ +want\+?="' .github/workflows/release.yaml)" | sort)"
check "they are the images the release workflow signs" test "$names" = "$signed"

while read -r name; do echo "${name}@$(digest "$name")"; done <<<"$names" >"$tmp/refs"

fresh
# shellcheck disable=SC2046 # one argument per file, here and below
run write "$tmp/refs" $(files)
check "every own image's digest is written" test "$rc" = 0
wrote=0
for c in "${charts[@]}"; do
  changed="$(diff "charts/$c/values.yaml" "$tmp/work/$c/values.yaml" | grep -c '^>' || true)"
  keys="$(hack/chart-digests.sh names "charts/$c/values.yaml" | wc -l | tr -d ' ')"
  check "${c}: only its ${keys} digest line(s) changed" test "$changed" = "$keys"
  wrote=$((wrote + changed))
done
check "ten digest lines in all (the operator's in two charts)" test "$wrote" = 10
check "each line holds its own image's digest" \
  grep -qx "    takecare-agents-mcp-front: \"$(digest takecare-agents-mcp-front)\"" "$tmp/work/takecare-cluster/values.yaml"
check "no key is left empty" bash -c "! grep -rqE '^    takecare-agents-[a-z-]+: \"\"\$' '$tmp/work'"
# shellcheck disable=SC2046
run write "$tmp/refs" $(files)
check "a second write on the same copy is refused" test "$rc" = 1
check "it says a digest is already there" grep -q 'already holds a digest' "$tmp/err"

refused() { # NAME MESSAGE: the last write failed, said why, and wrote nothing
  check "$1 is refused" test "$rc" = 1
  check "$1: the error says '$2'" grep -q "$2" "$tmp/err"
  check "$1: no file was changed" untouched
}
bad_refs() { # NAME MESSAGE: writes $tmp/bad into fresh copies
  fresh
  # shellcheck disable=SC2046
  run write "$tmp/bad" $(files)
  refused "$1" "$2"
}

sed '3s/.$//' "$tmp/refs" >"$tmp/bad"
bad_refs "a digest of 63 characters" 'not <own image>@sha256:<64 hex>'
sed '3s/@sha256:/@sha512:/' "$tmp/refs" >"$tmp/bad"
bad_refs "a digest that is not sha256" 'not <own image>@sha256:<64 hex>'
sed '3s/@.*$/@/' "$tmp/refs" >"$tmp/bad"
bad_refs "an image without its digest" 'not <own image>@sha256:<64 hex>'
# Only the 64 hex characters change: the line is refused for them alone.
awk -F'@sha256:' '{ print $1 "@sha256:" toupper($2) }' "$tmp/refs" >"$tmp/bad"
check "the list differs from the pushed one by the case of its hex alone" \
  bash -c "! cmp -s '$tmp/refs' '$tmp/bad' && tr 'A-F' 'a-f' <'$tmp/bad' | cmp -s - '$tmp/refs'"
bad_refs "a digest in upper case" 'not <own image>@sha256:<64 hex>'
{ cat "$tmp/refs"; echo "charts/takecare@$(digest chart)"; } >"$tmp/bad"
bad_refs "a chart's reference among the images" 'not <own image>@sha256:<64 hex>'
: >"$tmp/bad"
bad_refs "an empty list" 'missing or empty'
{ cat "$tmp/refs"; sed -n 1p "$tmp/refs"; } >"$tmp/bad"
bad_refs "an image listed twice" 'lists an image twice'
grep -v '^takecare-agents-mcp-front@' "$tmp/refs" >"$tmp/bad"
bad_refs "a chart's image that was not pushed" 'takecare-agents-mcp-front, which is not among the pushed images'
{ cat "$tmp/refs"; echo "takecare-agents-mcp-new@$(digest new)"; } >"$tmp/bad"
bad_refs "a pushed image no chart names" 'named by no chart: takecare-agents-mcp-new'

fresh
sed 's/^    takecare-agents-operator: ""$/    takecare-agents-operator: unquoted/' charts/takecare-crds/values.yaml >"$tmp/work/takecare-crds/values.yaml"
cp "$tmp/work/takecare-crds/values.yaml" "$tmp/kept"
check "the copy holds the line it cannot read" bash -c "! cmp -s charts/takecare-crds/values.yaml '$tmp/kept'"
# shellcheck disable=SC2046
run write "$tmp/refs" $(files)
check "a line of the block it cannot read is refused" test "$rc" = 1
check "the error names the line" grep -q 'not an own image and its digest' "$tmp/err"
check "the file is left as it was" cmp -s "$tmp/kept" "$tmp/work/takecare-crds/values.yaml"

fresh
grep -v '^    takecare-agents-' "charts/takecare-cluster/values.yaml" >"$tmp/work/takecare-cluster/values.yaml"
cp "$tmp/work/takecare-cluster/values.yaml" "$tmp/kept"
# shellcheck disable=SC2046
run write "$tmp/refs" $(files)
check "a chart without a key under images.digests is refused" test "$rc" = 1
check "the error says it would be published without a digest" grep -q 'published without a digest' "$tmp/err"
check "the other charts are left as they were" cmp -s charts/takecare/values.yaml "$tmp/work/takecare/values.yaml"

# The block ends at the next key of images: a sibling after digests is not
# read as digests, even when one of its keys is named like an own image.
fresh
awk '{ print } /^    takecare-agents-operator: ""$/ { print "  mirrors:"; print "    takecare-agents-operator: \"\"" }' \
  charts/takecare-crds/values.yaml >"$tmp/work/takecare-crds/values.yaml"
cp "$tmp/work/takecare-crds/values.yaml" "$tmp/kept"
check "the copy holds a sibling key after digests" \
  test "$(grep -c '^    takecare-agents-operator: ""$' "$tmp/kept")" = 2
# shellcheck disable=SC2046
run write "$tmp/refs" $(files)
check "a sibling key of images after digests does not stop the write" test "$rc" = 0
check "the digest is written under digests" \
  grep -qx "    takecare-agents-operator: \"$(digest takecare-agents-operator)\"" "$tmp/work/takecare-crds/values.yaml"
check "only that line changed: the sibling's key is left as it was" \
  test "$(diff "$tmp/kept" "$tmp/work/takecare-crds/values.yaml" | grep -c '^>' || true)" = 1
check "the sibling's key is still empty" \
  test "$(sed -n '/^  mirrors:$/{n;p;}' "$tmp/work/takecare-crds/values.yaml")" = '    takecare-agents-operator: ""'

# The packages, as helm package lays them out: <chart>/values.yaml.
package() { # DIR: one .tgz per chart of $tmp/work into DIR
  mkdir -p "$1"
  for c in "${charts[@]}"; do tar -czf "$1/$c.tgz" -C "$tmp/work" "$c/values.yaml"; done
}
pkgs() { for c in "${charts[@]}"; do echo "$1/$c.tgz"; done; }
fresh
package "$tmp/plain"
# shellcheck disable=SC2046
run write "$tmp/refs" $(files)
package "$tmp/pinned"
# shellcheck disable=SC2046
run check "$tmp/refs" $(pkgs "$tmp/pinned")
check "packages holding every digest pass" test "$rc" = 0
# shellcheck disable=SC2046
run check "$tmp/refs" $(pkgs "$tmp/plain")
check "packages made from the tree's values fail" test "$rc" = 1
check "the error names the image without a digest" grep -q 'has no digest' "$tmp/err"
sed "s/^takecare-agents-mcp-map@.*/takecare-agents-mcp-map@$(digest another)/" "$tmp/refs" >"$tmp/other"
# shellcheck disable=SC2046
run check "$tmp/other" $(pkgs "$tmp/pinned")
check "a package holding another digest than the pushed image's fails" test "$rc" = 1
check "the error names both digests" grep -q "takecare-agents-mcp-map holds $(digest takecare-agents-mcp-map), the pushed image is $(digest another)" "$tmp/err"
run check "$tmp/refs" "$tmp/pinned/takecare.tgz" "$tmp/pinned/takecare-crds.tgz"
check "a pushed image no package names fails" test "$rc" = 1
run check "$tmp/refs" "$tmp/pinned/absent.tgz"
check "a missing package fails" test "$rc" = 1
check "the error says the package does not exist" grep -q "absent.tgz does not exist" "$tmp/err"
run write "$tmp/refs"
check "a call without a values file is refused" test "$rc" = 2

exit "$failed"
