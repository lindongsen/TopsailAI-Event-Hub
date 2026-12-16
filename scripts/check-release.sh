#!/bin/sh
# Release precondition guard for Event Hub.
#
# `make release` refuses to act unless every mechanical precondition holds. This
# script is that check, kept separate from the release recipe so it can be run on
# its own and so the tests can exercise it without creating a tag.
#
# Usage:
#   scripts/check-release.sh [version-file]
#
# It proves the mechanical preconditions only. It proves nothing about whether
# the build succeeds, and it cannot prove who ran it: the approval is the human
# act of running `make release`, recorded in the shell history and in the tag.
#
# Every check prints what it found, so a refusal is readable without re-running
# the command under a debugger.

set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_root=$(CDPATH= cd -- "$script_dir/.." && pwd)

version_file=${1:-$repo_root/VERSION}

# The version file's path relative to the repository root, which is the path git
# knows it by. A caller may pass an absolute path, so it is converted rather than
# assumed to be relative.
case "$version_file" in
    "$repo_root"/*) version_rel=${version_file#"$repo_root"/} ;;
    /*) echo "refusing: version file $version_file is outside the repository $repo_root" >&2; exit 1 ;;
    *) version_rel=$version_file ;;
esac

fail() {
    echo "refusing to release: $1" >&2
    exit 1
}

# 1. The version file must exist and hold a valid bare product version. The
#    derivation script owns that judgement, so it is asked rather than repeated.
base=$("$script_dir/version.sh" base "$version_file") || fail "the version file is not a valid product version"

# 2. The tree must be clean. A dirty tree means the tagged commit would not
#    contain the bytes that were built, so the tag would name a build nobody can
#    reproduce. Untracked files count: a build artifact left behind is exactly
#    the kind of difference that makes a release unreproducible.
if [ -n "$(git -C "$repo_root" status --porcelain)" ]; then
    echo "the working tree is not clean:" >&2
    git -C "$repo_root" status --porcelain >&2
    fail "commit or remove the changes above, then run the release again"
fi

# 3. HEAD must contain this exact version value. A modified-but-uncommitted
#    version file is not a release candidate, because the tag would point at a
#    commit that does not contain the value.
if ! head_version=$(git -C "$repo_root" show "HEAD:$version_rel" 2>/dev/null); then
    fail "$version_rel is not present in HEAD; commit it before releasing"
fi

head_version=$(printf '%s' "$head_version" | tr -d '[:space:]')
if [ "$head_version" != "$base" ]; then
    fail "HEAD contains version '$head_version' but the working file holds '$base'; commit the version change"
fi

# 4. The tag must not already exist, locally or on the remote. A tag is never
#    moved, so an existing tag means this version was already released. Check if
#    it points to HEAD (idempotent skip) or a different commit (refuse).
tag="v$base"
if git -C "$repo_root" rev-parse -q --verify "refs/tags/$tag" >/dev/null 2>&1; then
    tag_commit=$(git -C "$repo_root" rev-list -n1 "$tag")
    head_commit=$(git -C "$repo_root" rev-parse HEAD)
    if [ "$tag_commit" = "$head_commit" ]; then
        echo "tag $tag already points at HEAD; nothing to release"
        exit 0
    else
        fail "tag $tag exists but points at $tag_commit, not HEAD ($head_commit); a tag is never moved or duplicated, ship a new version instead"
    fi
fi

if remote_tags=$(git -C "$repo_root" ls-remote --tags origin "refs/tags/$tag" 2>/dev/null); then
    if [ -n "$remote_tags" ]; then
        fail "tag $tag already exists on origin; a released version is never retagged, ship a new version instead"
    fi
else
    # An unreachable remote is not a pass. Releasing without being able to see
    # the remote would create a tag that may already exist there.
    fail "cannot read tags from origin; check the remote before releasing"
fi

# 5. The commit must be reachable from the branch being released, so the tag
#    marks a release rather than a detached experiment.
branch=$(git -C "$repo_root" rev-parse --abbrev-ref HEAD)
if [ "$branch" = "HEAD" ]; then
    fail "HEAD is detached; check out the release branch before releasing"
fi

echo "release preconditions hold for $tag on branch $branch at commit $(git -C "$repo_root" rev-parse --short HEAD)"
