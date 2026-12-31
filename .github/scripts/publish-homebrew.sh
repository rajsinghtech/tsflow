#!/usr/bin/env bash
# Writes the Homebrew formula for a published release to the tap.
# Usage: publish-homebrew.sh vX.Y.Z
# Needs GH_TOKEN to read the release and HOMEBREW_TAP_GITHUB_TOKEN to write the tap.
# With DRY_RUN=1 it prints the formula and writes nothing.
set -euo pipefail

tag="${1:?usage: publish-homebrew.sh vX.Y.Z}"
repo="${GITHUB_REPOSITORY:-rajsinghtech/tsflow}"
tap="${HOMEBREW_TAP:-rajsinghtech/homebrew-tap}"
path="Formula/tsflow.rb"
template="$(dirname "$0")/../homebrew/tsflow.rb.in"

if [[ ! "$tag" =~ ^v([0-9]+\.[0-9]+\.[0-9]+)$ ]]; then
    echo "not a release tag: $tag" >&2
    exit 1
fi
version="${BASH_REMATCH[1]}"

sums="$(gh release download "$tag" --repo "$repo" --pattern "tsflow_${version}_checksums.txt" --output -)"
formula="$(sed "s/@VERSION@/${version}/g" "$template")"
for platform in darwin-amd64 darwin-arm64 linux-amd64 linux-arm64; do
    sum="$(awk -v f="tsflow-${tag}-${platform}.tar.gz" '$2 == f { print $1 }' <<<"$sums")"
    if [[ ! "$sum" =~ ^[0-9a-f]{64}$ ]]; then
        echo "no checksum for ${platform} in ${tag}" >&2
        exit 1
    fi
    formula="${formula//@${platform/-/_}@/$sum}"
done

if [[ "${DRY_RUN:-}" == 1 ]]; then
    printf '%s\n' "$formula"
    exit 0
fi

if [[ -z "${HOMEBREW_TAP_GITHUB_TOKEN:-}" ]]; then
    echo "HOMEBREW_TAP_GITHUB_TOKEN is not set" >&2
    exit 1
fi
export GH_TOKEN="$HOMEBREW_TAP_GITHUB_TOKEN"

current="$(gh api "repos/${tap}/contents/${path}")"
sha="$(jq -r .sha <<<"$current")"
existing="$(jq -r .content <<<"$current" | base64 -d)"
if [[ "$existing" == "$formula" ]]; then
    echo "${tap} already has ${tag}"
    exit 0
fi
old="$(sed -n 's/^  version "\(.*\)"$/\1/p' <<<"$existing")"
if [[ -n "$old" && "$old" != "$version" && "$(printf '%s\n%s\n' "$old" "$version" | sort -V | tail -1)" == "$old" ]]; then
    echo "${tap} has ${old}, which is newer than ${version}" >&2
    exit 1
fi

jq -n --arg sha "$sha" --arg message "Brew formula update for tsflow version ${tag}" \
    --arg content "$(printf '%s\n' "$formula" | base64 -w0)" \
    --arg name "${HOMEBREW_COMMIT_NAME:-}" --arg email "${HOMEBREW_COMMIT_EMAIL:-}" \
    '{sha: $sha, message: $message, content: $content}
     + (if $name != "" and $email != "" then {committer: {name: $name, email: $email}, author: {name: $name, email: $email}} else {} end)' |
    gh api --method PUT "repos/${tap}/contents/${path}" --input - --jq .commit.html_url
