#!/usr/bin/env bash
set -euo pipefail

profile=${1:?profile is required}
output=${2:?output path is required}
root=$(dirname "$(dirname "$0")")

export MOSDNS_STATE_DIR="/var/lib/mosdns"
export QUERY_AUDIT_INCLUDE_ANSWERS=false
# 默认模板用于 compose/local/integration；binary 使用生产默认模板。
template="$root/deploy/mosdns/config.yaml.tmpl"
# 国内 bootstrap DNS，用于解析 DoH 上游域名，避免解析自身依赖上游。
export DEFAULT_BOOTSTRAP_DNS="223.5.5.5:53"

case "$profile" in
  compose)
    export MOSDNS_API_LISTEN="0.0.0.0:9091" MOSDNS_RULES_DIR="/etc/mosdns/rules" MOSDNS_TOKEN_FILE="/run/secrets/mosdns_control_token" DNS_LISTEN="0.0.0.0:53" MOSDNS_CONFIG_FILE="/etc/mosdns/config.yaml"
    export QUERY_AUDIT_ENDPOINT="http://controller:8081/internal/v1/query-events/batch" QUERY_AUDIT_QUEUE_SIZE=65536 QUERY_AUDIT_BATCH_SIZE=256 QUERY_AUDIT_TIMEOUT="2s" QUERY_AUDIT_RETRIES=1 CACHE_SIZE=4096
    export DEFAULT_UPSTREAM_CONCURRENT=1 DEFAULT_UPSTREAM_SOCKS5="" DEFAULT_UPSTREAM_TAG="ali_doh" DEFAULT_UPSTREAM_ADDR="https://dns.alidns.com/dns-query"
    ;;
  local)
    export MOSDNS_API_LISTEN="127.0.0.1:19091" MOSDNS_STATE_DIR="../.local/mosdns" MOSDNS_RULES_DIR="../deploy/mosdns/rules" MOSDNS_TOKEN_FILE="../.local/mosdns_control_token" DNS_LISTEN="0.0.0.0:5353" MOSDNS_CONFIG_FILE="../deploy/local/mosdns.yaml"
    export QUERY_AUDIT_ENDPOINT="http://127.0.0.1:18081/internal/v1/query-events/batch" QUERY_AUDIT_QUEUE_SIZE=1024 QUERY_AUDIT_BATCH_SIZE=32 QUERY_AUDIT_TIMEOUT="2s" QUERY_AUDIT_RETRIES=1 CACHE_SIZE=256
    export DEFAULT_UPSTREAM_CONCURRENT=1 DEFAULT_UPSTREAM_SOCKS5="" DEFAULT_UPSTREAM_TAG="google_doh" DEFAULT_UPSTREAM_ADDR="https://dns.google/dns-query"
    ;;
  integration)
    export MOSDNS_API_LISTEN="0.0.0.0:9091" MOSDNS_RULES_DIR="/etc/mosdns/rules" MOSDNS_TOKEN_FILE="/run/secrets/mosdns_control_token" DNS_LISTEN="0.0.0.0:5353" MOSDNS_CONFIG_FILE="/etc/mosdns/config.integration.yaml"
    export QUERY_AUDIT_ENDPOINT="http://127.0.0.1:1/internal/v1/query-events/batch" QUERY_AUDIT_QUEUE_SIZE=32 QUERY_AUDIT_BATCH_SIZE=8 QUERY_AUDIT_TIMEOUT="100ms" QUERY_AUDIT_RETRIES=0 CACHE_SIZE=64
    export DEFAULT_UPSTREAM_CONCURRENT=1 DEFAULT_UPSTREAM_SOCKS5="" DEFAULT_UPSTREAM_TAG="mock_default" DEFAULT_UPSTREAM_ADDR="udp://mock-default:53"
    ;;
  binary)
    export MOSDNS_API_LISTEN="127.0.0.1:9091" MOSDNS_RULES_DIR="/etc/mosdns-manager/mosdns/rules" MOSDNS_TOKEN_FILE="/etc/mosdns-manager/mosdns_control_token" DNS_LISTEN="0.0.0.0:5335" MOSDNS_CONFIG_FILE="/etc/mosdns-manager/mosdns/config.yaml"
    export QUERY_AUDIT_ENDPOINT="http://127.0.0.1:8081/internal/v1/query-events/batch" QUERY_AUDIT_QUEUE_SIZE=65536 QUERY_AUDIT_BATCH_SIZE=256 QUERY_AUDIT_TIMEOUT="2s" QUERY_AUDIT_RETRIES=1 CACHE_SIZE=10240 QUERY_AUDIT_INCLUDE_ANSWERS=true
    export DEFAULT_UPSTREAM_CONCURRENT=1 DEFAULT_UPSTREAM_SOCKS5="" DEFAULT_UPSTREAM_TAG="ali_doh" DEFAULT_UPSTREAM_ADDR="https://dns.alidns.com/dns-query"
    template="$root/deploy/mosdns/config.binary.yaml.tmpl"
    ;;
  *) echo "unknown mosdns configuration profile: $profile" >&2; exit 2 ;;
esac

mkdir -p "$(dirname "$output")"
envsubst '$MOSDNS_API_LISTEN $MOSDNS_STATE_DIR $MOSDNS_RULES_DIR $MOSDNS_TOKEN_FILE $QUERY_AUDIT_ENDPOINT $QUERY_AUDIT_QUEUE_SIZE $QUERY_AUDIT_BATCH_SIZE $QUERY_AUDIT_TIMEOUT $QUERY_AUDIT_RETRIES $MOSDNS_CONFIG_FILE $QUERY_AUDIT_INCLUDE_ANSWERS $CACHE_SIZE $DEFAULT_UPSTREAM_CONCURRENT $DEFAULT_UPSTREAM_SOCKS5 $DEFAULT_UPSTREAM_TAG $DEFAULT_UPSTREAM_ADDR $DEFAULT_BOOTSTRAP_DNS $DNS_LISTEN' < "$template" > "$output"
