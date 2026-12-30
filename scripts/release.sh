#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

VERSION="$(jq -r .version mygo.json)"
TAG="v${VERSION}"
REPO="$(jq -r '.updates.github // "sliiu/nook"' mygo.json)"

# Load updater private key if not already set in environment
if [ -z "${MYGO_UPDATER_PRIVATE_KEY:-}" ] && [ -f "$HOME/.config/mygo/update-keys/mygo-update.key" ]; then
  MYGO_UPDATER_PRIVATE_KEY="$(cat "$HOME/.config/mygo/update-keys/mygo-update.key")"
  export MYGO_UPDATER_PRIVATE_KEY
fi

# Resolve GitHub token via gh CLI if GH_TOKEN is not set
if [ -z "${GH_TOKEN:-}" ]; then
  GH_TOKEN="$(gh auth token)"
  export GH_TOKEN
fi

# Resolve macOS signing identity (prefer APPLE_SIGNING_IDENTITY, then Developer ID Application, fallback to ad-hoc "-")
SIGN_IDENTITY="${APPLE_SIGNING_IDENTITY:-}"
if [ -z "$SIGN_IDENTITY" ]; then
  SIGN_IDENTITY="$(
    security find-identity -v -p codesigning 2>/dev/null \
      | sed -n 's/.*"\(Developer ID Application: [^"]*\)".*/\1/p' \
      | head -n 1 || true
  )"
fi
if [ -z "$SIGN_IDENTITY" ]; then
  SIGN_IDENTITY="-"
fi

echo "==> Building Nook ${TAG} (repo: ${REPO})"
echo "==> Signing identity: ${SIGN_IDENTITY}"
if [ -n "${MYGO_UPDATER_PRIVATE_KEY:-}" ]; then
  echo "==> Updater signing key: loaded"
else
  echo "==> Updater signing key: not found (building without update archive signing)"
fi

# Ensure draft release exists before uploading
if ! gh release view "$TAG" --repo "$REPO" > /dev/null 2>&1; then
  echo "==> Creating draft release ${TAG} on ${REPO}"
  gh release create "$TAG" --repo "$REPO" \
    --draft --title "$TAG" --generate-notes
fi

# Build .app, .dmg, update archives, deltas, and upload to GitHub release
CGO_ENABLED=1 go run github.com/egoist/mygo/cmd/mygo build \
  -sign "$SIGN_IDENTITY" \
  -upload

echo "==> Verifying app bundle signature"
codesign --verify --deep --strict --verbose=2 dist/darwin-*/Nook.app

echo "==> Done! Release assets uploaded to ${REPO} (${TAG}):"
gh release view "$TAG" --repo "$REPO" --json url,isDraft,assets --jq '{url, isDraft, assets: [.assets[].name]}'

if [ "$(gh release view "$TAG" --repo "$REPO" --json isDraft --jq .isDraft)" = "false" ]; then
  echo "==> Triggering GitHub Pages deploy"
  gh workflow run pages.yml --repo "$REPO"
else
  echo "==> Release is still a draft; Pages will auto-deploy when published."
fi
