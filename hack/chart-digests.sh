#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# Writes the digests of TakeCare's own images into the charts the release
# packages, so that a released chart names each of them <tag>@sha256:…
# (spec 17, SUP-01; docs/release.md). A digest exists only once its image is
# pushed: the release pushes the images, reads their digests, runs this, and
# packages the charts again (make chart-package CHART_DIGESTS=…).
#
#   hack/chart-digests.sh names VALUES...
#   hack/chart-digests.sh write REFS VALUES...
#   hack/chart-digests.sh check REFS PACKAGE...
#
# The own images of a chart are the keys of images.digests in its
# values.yaml, empty in the repository: that list is the only one. REFS holds
# one line per pushed image, <name>@sha256:<64 hex>, and nothing else.
#
#   names  prints the own images the VALUES files name, each once.
#   write  sets every key of every VALUES file to its image's digest. It
#          refuses a malformed REFS line, an image listed twice, a key
#          without a pushed image, a key that already holds a digest, a
#          pushed image no chart names, and a file without the block.
#          Nothing is written unless every file can be: no chart is left
#          half done.
#   check  reads values.yaml inside each PACKAGE (.tgz) and fails unless
#          every key holds its image's digest, and every pushed image is
#          named by a package: what is published, not what was meant.
set -euo pipefail

usage() {
  echo "usage: $0 names VALUES... | write REFS VALUES... | check REFS PACKAGE..." >&2
  exit 2
}
die() {
  echo "chart-digests: $*" >&2
  exit 1
}

# entries FILE: one "name value" line per key of images.digests, the value
# "-" when empty. Any other line in the block fails: a key this script
# cannot read would otherwise be left without its digest, silently.
entries() {
  awk '
    function fail(msg) { printf "%s:%d: %s\n", FILENAME, NR, msg > "/dev/stderr"; bad = 1 }
    /^images:[[:space:]]*$/ { images = 1; next }
    /^[^[:space:]#]/ { images = 0; digests = 0 }
    images && /^  digests:[[:space:]]*$/ { digests = 1; next }
    digests && /^  [^[:space:]#]/ { digests = 0 }
    digests && !/^[[:space:]]*(#.*)?$/ {
      if ($0 !~ /^    takecare-agents-[a-z0-9-]+: "(sha256:[0-9a-f]+)?"$/) { fail("not an own image and its digest: " $0); next }
      name = $1; sub(/:$/, "", name)
      value = $2; gsub(/"/, "", value)
      if (name in seen) { fail("listed twice: " name); next }
      seen[name] = 1
      print name, (value == "" ? "-" : value)
    }
    END { exit bad }
  ' "$1"
}

# read_refs FILE: fails unless FILE is a list of pushed images by digest.
read_refs() {
  local line dup
  [[ -s "$1" ]] || die "$1 is missing or empty: no pushed image, no digest to write"
  while IFS= read -r line || [[ -n "$line" ]]; do
    [[ "$line" =~ ^takecare-agents-[a-z0-9-]+@sha256:[0-9a-f]{64}$ ]] ||
      die "$1: not <own image>@sha256:<64 hex>: '${line}'"
  done <"$1"
  dup="$(cut -d@ -f1 "$1" | sort | uniq -d | paste -sd' ' -)"
  [[ -z "$dup" ]] || die "$1 lists an image twice: ${dup}"
}

digest_of() { awk -F@ -v name="$2" '$1 == name { print $2 }' "$1"; }

# holds REFS LABEL FILE: fails unless every key of FILE's images.digests
# holds the digest REFS gives its image; records the images it met.
holds() {
  local list name value want
  list="$(entries "$3")" || die "$2: images.digests cannot be read"
  [[ -n "$list" ]] || die "$2 has no key under images.digests: it would be published without a digest"
  while read -r name value; do
    want="$(digest_of "$1" "$name")"
    [[ -n "$want" ]] || die "$2 names ${name}, which is not among the pushed images"
    [[ "$value" != "-" ]] || die "$2: ${name} has no digest"
    [[ "$value" == "$want" ]] || die "$2: ${name} holds ${value}, the pushed image is ${want}"
    echo "$name" >>"$tmp/met"
  done <<<"$list"
}

# all_met REFS: fails when a pushed image is named by no chart.
all_met() {
  local unmet
  unmet="$(cut -d@ -f1 "$1" | sort | comm -23 - <(sort -u "$tmp/met") | paste -sd' ' -)"
  [[ -z "$unmet" ]] || die "pushed, and named by no chart: ${unmet}"
}

[[ $# -ge 2 ]] || usage
mode="$1"
shift
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
: >"$tmp/met"

case "$mode" in
  names)
    for values in "$@"; do
      list="$(entries "$values")" || die "${values}: images.digests cannot be read"
      [[ -n "$list" ]] || die "${values} has no key under images.digests"
      cut -d' ' -f1 <<<"$list" >>"$tmp/met"
    done
    sort -u "$tmp/met"
    ;;
  write)
    [[ $# -ge 2 ]] || usage
    refs="$1"
    shift
    read_refs "$refs"
    n=0
    for values in "$@"; do
      n=$((n + 1))
      list="$(entries "$values")" || die "${values}: images.digests cannot be read"
      [[ -n "$list" ]] || die "${values} has no key under images.digests: it would be published without a digest"
      if grep -qv ' -$' <<<"$list"; then
        die "${values} already holds a digest: write into a fresh copy of the chart"
      fi
      awk -v refs="$refs" '
        BEGIN { while ((getline line < refs) > 0) { split(line, part, "@"); digest[part[1]] = part[2] } }
        /^images:[[:space:]]*$/ { images = 1; print; next }
        /^[^[:space:]#]/ { images = 0; digests = 0 }
        images && /^  digests:[[:space:]]*$/ { digests = 1; print; next }
        digests && /^  [^[:space:]#]/ { digests = 0 }
        digests && /^    takecare-agents-[a-z0-9-]+: ""$/ {
          name = $1; sub(/:$/, "", name)
          printf "    %s: \"%s\"\n", name, digest[name]
          next
        }
        { print }
      ' "$values" >"$tmp/values-${n}"
      # Checked before anything is replaced.
      holds "$refs" "$values" "$tmp/values-${n}"
    done
    all_met "$refs"
    n=0
    for values in "$@"; do
      n=$((n + 1))
      cat "$tmp/values-${n}" >"$values"
      echo "${values}: $(entries "$values" | wc -l | tr -d ' ') digest(s) written"
    done
    ;;
  check)
    [[ $# -ge 2 ]] || usage
    refs="$1"
    shift
    read_refs "$refs"
    for pkg in "$@"; do
      [[ -f "$pkg" ]] || die "${pkg} does not exist"
      entry="$(tar -tzf "$pkg" | grep -E '^[^/]+/values\.yaml$' || true)"
      [[ -n "$entry" && "$(wc -l <<<"$entry")" -eq 1 ]] || die "${pkg} does not hold one values.yaml at its root"
      tar -xOzf "$pkg" "$entry" >"$tmp/packaged.yaml"
      holds "$refs" "$pkg" "$tmp/packaged.yaml"
      echo "${pkg}: every own image by digest"
    done
    all_met "$refs"
    ;;
  *) usage ;;
esac
