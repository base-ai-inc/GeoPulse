#!/usr/bin/env sh
# Deploys the GeoPulse region agent to Fly.io: one app, one Machine per region.
#   scripts/fly-deploy.sh [app] [regions]
#   scripts/fly-deploy.sh geopulse-agents iad,sjc,lhr,fra,sin,nrt
# Needs flyctl, signed in (fly auth login), and GEOPULSE_AGENT_SECRET in .env.
set -eu
cd "$(dirname "$0")/.."

APP="${1:-geopulse-agents}"
REGIONS="${2:-iad,sjc,lhr,fra,sin,nrt}"
FLY="$(command -v fly || command -v flyctl || true)"
[ -n "$FLY" ] || { echo "flyctl not found: curl -L https://fly.io/install.sh | sh" >&2; exit 1; }
echo "$APP" | grep -Eq '^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$' || { echo "bad app name" >&2; exit 1; }
echo "$REGIONS" | grep -Eq '^[a-z]{3}(,[a-z]{3})*$' || { echo "regions: comma-separated 3-letter codes" >&2; exit 1; }

SECRET="$(sed -n 's/^[[:space:]]*GEOPULSE_AGENT_SECRET[[:space:]]*=[[:space:]]*//p' .env 2>/dev/null | head -n1 | tr -d '\r"'"'")"
[ "${#SECRET}" -ge 32 ] || { echo "GEOPULSE_AGENT_SECRET missing or < 32 chars in .env" >&2; exit 1; }
"$FLY" auth whoami >/dev/null

"$FLY" status --app "$APP" >/dev/null 2>&1 || "$FLY" apps create "$APP"
printf 'GEOPULSE_AGENT_SECRET=%s\n' "$SECRET" | "$FLY" secrets import --app "$APP" --stage >/dev/null
FIRST="${REGIONS%%,*}"
"$FLY" deploy . --config deploy/fly.toml --dockerfile deploy/agent.Dockerfile --app "$APP" \
  --primary-region "$FIRST" --ha=false --remote-only --yes
# Current flyctl applies the count to each listed region.
"$FLY" scale count 1 --region "$REGIONS" --app "$APP" --yes

echo
echo "Done. In GeoPulse open Admin -> Region agents -> Fly.io agents and enter:"
echo "  App name: $APP"
echo "  Regions:  $REGIONS"
