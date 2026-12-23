#!/usr/bin/env bash
# Checks out Conch at the commit in CONCH_COMMIT, into .conch/ (gitignored).
# CONCH_REF names another commit instead, for the scheduled job.
# Conch is AGPL-3.0: tests read its fixtures from there, and nothing is copied here.
set -euo pipefail
cd "$(dirname "$0")/.."
commit=${CONCH_REF:-$(cat CONCH_COMMIT)}
[[ $commit =~ ^[0-9a-f]{40}$ ]] || { echo "CONCH_COMMIT or CONCH_REF must hold one full commit id" >&2; exit 1; }
[ -e .conch/.git ] || git init -q .conch
if [ "$(git -C .conch rev-parse -q --verify HEAD || true)" != "$commit" ]; then
  git -C .conch fetch -q --depth 1 https://github.com/njdaniel/conch.git "$commit"
  git -C .conch checkout -q --detach "$commit"
fi
echo "Conch $commit is in .conch/"
