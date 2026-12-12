#!/bin/sh
# Version derivation for Event Hub.
#
# VERSION holds the bare product version and is the single source of truth. This
# script is the only place that reads it and the only place that derives a
# version string from it, so the Makefile, the release guard and the tests cannot
# disagree about what the version is. A second implementation of the derivation
# would be a second answer to one question.
#
# Usage:
#   scripts/version.sh base  [version-file]   print the bare product version
#   scripts/version.sh dev   [version-file]   print the development build version
#   scripts/version.sh check [version-file]   validate, print nothing on success
#
# The version file defaults to VERSION at the repository root, which is the
# directory above this script. A caller may name another file, which is how the
# tests point the guard at a deliberately malformed value.
#
# Exit status is 0 on success and 1 on any refusal. Every refusal names the
# offending value and the shape that was expected, because a guard that fails
# without saying why is a guard someone disables.

set -eu

# Resolve the repository root from this script's own location rather than from
# the caller's working directory, so the default version file is the same one
# whatever directory the script is invoked from.
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$script_dir/.." && pwd)

command=${1:-}
version_file=${2:-$repo_root/VERSION}

usage() {
    echo "usage: $0 {base|dev|check} [version-file]" >&2
    exit 1
}

case "$command" in
    base|dev|check) ;;
    *) usage ;;
esac

if [ ! -f "$version_file" ]; then
    echo "refusing: version file $version_file does not exist" >&2
    exit 1
fi

# Read the value and strip surrounding whitespace. A trailing newline is normal;
# a trailing space or a second line is not, and is reported rather than trimmed
# away silently, because a version file that holds more than the version is a
# file whose other content nobody reads.
raw=$(cat -- "$version_file")
base=$(printf '%s' "$raw" | tr -d '[:space:]')

if [ -z "$base" ]; then
    echo "refusing: version file $version_file is empty" >&2
    exit 1
fi

if [ "$base" != "$(printf '%s' "$raw" | sed -e 's/[[:space:]]*$//')" ]; then
    echo "refusing: version file $version_file holds more than the version: '$raw'" >&2
    exit 1
fi

# The product version is exactly three numeric components. Anything else is a
# different kind of string: a tag name, a package version carrying a revision, a
# pre-release suffix, or a typo. Each is refused here rather than carried into a
# binary that would then report a version no release ever had.
if ! printf '%s' "$base" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'; then
    echo "refusing: version '$base' is not a bare 0.x.y product version" >&2
    echo "expected three numeric components, for example 0.1.0" >&2
    exit 1
fi

if [ "$command" = "base" ]; then
    printf '%s\n' "$base"
    exit 0
fi

# The development stamp is derived from the commit, never from the build clock: a
# build-time stamp makes one commit produce different versions on two machines
# and inverts the order when a clock steps backwards.
if ! commit_time=$(TZ=UTC git -C "$repo_root" show -s --format=%cd --date=format-local:%Y%m%d%H%M%S HEAD 2>/dev/null); then
    echo "refusing: cannot read the commit time; is $repo_root a git checkout with a commit?" >&2
    exit 1
fi

if ! commit_short=$(git -C "$repo_root" rev-parse --short HEAD 2>/dev/null); then
    echo "refusing: cannot read the short commit; is $repo_root a git checkout with a commit?" >&2
    exit 1
fi

if [ -z "$commit_time" ] || [ -z "$commit_short" ]; then
    echo "refusing: the commit time or short commit is empty" >&2
    exit 1
fi

dev_version="$base-0.dev$commit_time.$commit_short"

# Re-validate the assembled string. The components were validated individually,
# but the concatenation is what a consumer reads, so it is checked as a whole.
if ! printf '%s' "$dev_version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+-0\.dev[0-9]{14}\.[0-9a-f]+$'; then
    echo "refusing: derived version '$dev_version' does not match the development shape" >&2
    exit 1
fi

if [ "$command" = "dev" ]; then
    printf '%s\n' "$dev_version"
    exit 0
fi

# check: validated, and the caller asked for no output.
exit 0
