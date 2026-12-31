#!/usr/bin/env bash
set -euo pipefail

INFRA_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$INFRA_DIR"

ACTION="deploy"
if [[ $# -gt 0 ]]; then
  case "$1" in
    deploy|remove|diff)
      ACTION="$1"
      shift
      ;;
    -h|--help)
      echo "Usage: $0 [deploy|remove|diff] [sst args...]"
      exit 0
      ;;
    *)
      echo "Usage: $0 [deploy|remove|diff] [sst args...]" >&2
      exit 1
      ;;
  esac
fi

if ! command -v bun >/dev/null 2>&1; then
  echo "deploy.sh: bun is required but was not found in PATH" >&2
  exit 1
fi

if [[ -f "${INFRA_DIR}/.env" ]]; then
  set -a
  # shellcheck disable=SC1091
  source "${INFRA_DIR}/.env"
  set +a
fi

# Choose the admin SSH key first, so a missing key fails before any other work.
if [[ "$ACTION" != "remove" ]]; then
  # shellcheck source=select-admin-key.sh
  source "${INFRA_DIR}/scripts/select-admin-key.sh"
  select_admin_key
fi

if [[ ! -d "${INFRA_DIR}/node_modules" ]]; then
  echo "==> Installing infra dependencies..."
  bun install
fi

if [[ ! -f "${INFRA_DIR}/.sst/platform/config.d.ts" ]]; then
  echo "==> Installing SST providers..."
  bunx sst install
fi

STAGE_NAME="${STAGE:-production}"
exec bunx sst "$ACTION" --stage "$STAGE_NAME" "$@"
