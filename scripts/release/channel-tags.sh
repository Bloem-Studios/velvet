#!/bin/sh
# Prints the moving image tags a release tag gets, one per line, for the release publish job.
#
#   channel-tags.sh <version>    run inside a checkout that has every release tag
#
#   latest  the newest stable release (v1.2.3)
#   beta    the newest beta, rc or stable release, so it never sticks on an old beta
#
# A tag moves only when <version> is the newest release in its channel, so publishing an older
# release never moves it back. Alpha and unknown pre-release kinds get no moving tags.
set -eu

[ "$#" = 1 ] || { echo "usage: $0 <version>" >&2; exit 2; }
version=$1

release_pattern='^v[0-9]+\.[0-9]+\.[0-9]+(-(alpha|beta|rc)\.[0-9]+)?$'

# stable, rc, beta or alpha.
kind() {
	case $1 in
	*-*) pre=${1#*-}; echo "${pre%%.*}" ;;
	*) echo stable ;;
	esac
}

printf '%s\n' "$version" | grep -Eq "$release_pattern" || exit 0
git rev-parse -q --verify "refs/tags/$version" >/dev/null || { echo "$0: no tag $version" >&2; exit 1; }

# Newest first. The suffix rule sorts v1.0.0-rc.1 before v1.0.0, as semver does.
releases=$(git -c versionsort.suffix=- tag -l --sort=-v:refname 'v*' | grep -E "$release_pattern")

# Prints <channel> when <version> is the newest release whose kind is one of the rest.
channel() {
	name=$1; shift
	newest=$(printf '%s\n' "$releases" | while read -r tag; do
		k=$(kind "$tag")
		for allowed; do [ "$k" = "$allowed" ] && { echo "$tag"; break; }; done
	done | head -n 1)
	[ "$newest" = "$version" ] && echo "$name" || true
}

channel latest stable
channel beta stable rc beta
