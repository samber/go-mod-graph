#!/usr/bin/env bash
# Purge Cloudflare cache by tag or by hostname. Never purges everything.
#
#   cf-purge.sh tags  <tag>...   e.g. cf-purge.sh tags latest lists
#   cf-purge.sh hosts <host>...  e.g. cf-purge.sh hosts go-mod-graph.samber.dev
#
# Env: CF_API_TOKEN (Zone > Cache Purge), CF_ZONE_ID. Shared by the weekly crawl
# and the purge-cache workflows.
set -euo pipefail

if [ "$#" -lt 2 ]; then
  echo "usage: cf-purge.sh tags|hosts <value>..." >&2
  exit 2
fi
mode="$1"
shift
case "$mode" in
  tags | hosts) ;;
  *)
    echo "::error::unknown purge mode: $mode" >&2
    exit 2
    ;;
esac
: "${CF_API_TOKEN:?CF_API_TOKEN is not set}"
: "${CF_ZONE_ID:?CF_ZONE_ID is not set}"

body=$(jq -cn --arg mode "$mode" '{($mode): $ARGS.positional}' --args -- "$@")
echo "Purging by $mode: $body"

# The token goes through a curl config on stdin so it never appears in argv.
# 5 retries within 5 min cover 429 and 5xx: curl honors Retry-After on 429 and 503.
if ! resp=$(curl --silent --show-error --fail-with-body \
  --retry 5 --retry-all-errors --retry-max-time 300 --max-time 60 \
  --request POST \
  --header "Content-Type: application/json" \
  --data "$body" \
  --config - \
  "https://api.cloudflare.com/client/v4/zones/${CF_ZONE_ID}/purge_cache" \
  <<<"header = \"Authorization: Bearer ${CF_API_TOKEN}\""); then
  echo "::error::Cloudflare purge request failed"
  echo "$resp"
  exit 1
fi

if [ "$(jq -r '.success' <<<"$resp")" != "true" ]; then
  echo "::error::Cloudflare purge was not successful"
  echo "$resp"
  exit 1
fi
echo "Purge accepted."
