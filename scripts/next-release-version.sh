#!/usr/bin/env bash
set -euo pipefail

# Compute the next stable semantic release version (vMAJOR.MINOR.PATCH) for HEAD.
#
# Behavior:
# - If HEAD is already tagged with a stable vMAJOR.MINOR.PATCH tag, prints
#   nothing and exits 0 (signaling the caller to skip a duplicate release).
# - Finds the highest existing stable tag matching ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$
#   (ignoring sdk/v* and prerelease tags such as v0.13.0-rc1).
# - If no stable tag exists, outputs v0.1.0.
# - Inspects commit subjects and merge-commit PR titles in LAST_TAG..HEAD:
#   - Any conventional `feat` (e.g. `feat:`, `feat(ui):`, `feat!:`) bumps MINOR
#     and resets PATCH to 0.
#   - Otherwise bumps PATCH.
#
# Usage:
#   scripts/next-release-version.sh [repo-dir]

REPO_DIR="${1:-.}"
if ! git -C "$REPO_DIR" rev-parse --git-dir >/dev/null 2>&1; then
  echo "ERROR: not a git repository: $REPO_DIR" >&2
  exit 2
fi

STABLE_RE='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
FEAT_RE='^(feat(\([^)]*\))?!?:|[a-z]+(\([^)]*\))?!:)[[:space:]]'

if git -C "$REPO_DIR" tag --points-at HEAD 'v*' | grep -Eq "$STABLE_RE"; then
  exit 0
fi

LAST_TAG="$(git -C "$REPO_DIR" tag -l 'v*' --sort=-v:refname | grep -E "$STABLE_RE" | head -n 1 || true)"

if [ -z "$LAST_TAG" ]; then
  printf '%s\n' "v0.1.0"
  exit 0
fi

VERSION_CORE="${LAST_TAG#v}"
IFS='.' read -r MAJOR MINOR PATCH <<< "$VERSION_CORE"

BUMP="patch"
if git -C "$REPO_DIR" log "${LAST_TAG}..HEAD" --format='%s' | grep -Eq "$FEAT_RE"; then
  BUMP="minor"
else
  while IFS= read -r sha; do
    [ -z "$sha" ] && continue
    first_body="$(git -C "$REPO_DIR" show -s --format='%b' "$sha" | awk 'NF { sub(/^[[:space:]]+/, ""); print; exit }')"
    if printf '%s\n' "$first_body" | grep -Eq "$FEAT_RE"; then
      BUMP="minor"
      break
    fi
  done < <(git -C "$REPO_DIR" log "${LAST_TAG}..HEAD" --merges --format='%H')
fi

if [ "$BUMP" = "minor" ]; then
  printf 'v%d.%d.0\n' "$MAJOR" "$((MINOR + 1))"
else
  printf 'v%d.%d.%d\n' "$MAJOR" "$MINOR" "$((PATCH + 1))"
fi
