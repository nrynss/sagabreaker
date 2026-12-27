#!/bin/sh
# Build the release image with usage events (PostHog) in the page.
#
# Usage: deploy/build-image.sh [tag]
#   deploy/build-image.sh            -> sagabreaker:local
#   deploy/build-image.sh t9-next    -> sagabreaker:t9-next and sagabreaker:local
#
# The project token is built into the page, so a release made without it
# silently sends nothing. This script reads it from the repository's
# GitHub variables and stops if it is missing. The token is public: every
# visitor's browser receives it. To use other values, set them in the shell.
# For an image without usage events, run plain `docker build` instead.
set -eu
cd "$(dirname "$0")/.."

fail() { echo "build-image: $*" >&2; exit 1; }

[ $# -le 1 ] || fail "usage: deploy/build-image.sh [tag]"
case "${1:-}" in
  -*|*[!A-Za-z0-9_.-]*) fail "not a plain tag name: $1" ;;
esac

if [ -n "${VITE_PUBLIC_POSTHOG_PROJECT_TOKEN:-}" ]; then
  echo "build-image: using the token set in the shell, not the one on GitHub" >&2
else
  VITE_PUBLIC_POSTHOG_PROJECT_TOKEN="$(gh variable get VITE_PUBLIC_POSTHOG_PROJECT_TOKEN)" \
    || fail "no token: sign in with 'gh auth login', or set VITE_PUBLIC_POSTHOG_PROJECT_TOKEN"
fi
if [ -n "${VITE_PUBLIC_POSTHOG_HOST:-}" ]; then
  echo "build-image: using the host set in the shell, not the one on GitHub" >&2
else
  VITE_PUBLIC_POSTHOG_HOST="$(gh variable get VITE_PUBLIC_POSTHOG_HOST)" \
    || fail "no host: sign in with 'gh auth login', or set VITE_PUBLIC_POSTHOG_HOST"
fi
export VITE_PUBLIC_POSTHOG_PROJECT_TOKEN VITE_PUBLIC_POSTHOG_HOST

# A personal key (phx_...) is private and must never reach the page.
case "$VITE_PUBLIC_POSTHOG_PROJECT_TOKEN" in
  phc_?*) ;;
  *) fail "the token must be the public project token, which starts with phc_" ;;
esac

# Tag only after the check below, so a bad build never becomes :local.
IIDFILE="$(mktemp)"
trap 'rm -f "$IIDFILE"' EXIT
docker build --iidfile "$IIDFILE" \
  --build-arg VITE_PUBLIC_POSTHOG_PROJECT_TOKEN \
  --build-arg VITE_PUBLIC_POSTHOG_HOST .
IMAGE="$(cat "$IIDFILE")"

# The page is embedded in the binary.
docker run --rm --entrypoint grep "$IMAGE" \
  -qF "$VITE_PUBLIC_POSTHOG_PROJECT_TOKEN" /usr/local/bin/sagabreaker \
  || fail "the token is not in the built image; nothing was tagged"

if [ -n "${1:-}" ]; then docker tag "$IMAGE" "sagabreaker:$1"; fi
docker tag "$IMAGE" sagabreaker:local

COMMIT="$(git rev-parse --short HEAD)"
[ -z "$(git status --porcelain)" ] || COMMIT="$COMMIT with uncommitted changes"
echo "Built $IMAGE"
echo "from $COMMIT, tagged sagabreaker:local${1:+ and sagabreaker:$1}, with usage events."
