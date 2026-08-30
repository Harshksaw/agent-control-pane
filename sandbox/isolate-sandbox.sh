#!/usr/bin/env bash
set -euo pipefail

SUBNET="${SANDBOX_SUBNET:-172.30.0.0/24}"
CHAIN="DOCKER-USER"

require_root() {
    if [ "$(id -u)" -ne 0 ]; then
        echo "run as root: sudo $0 $*" >&2
        exit 1
    fi
}

host_ips() {
    ip -4 -o addr show scope global | awk '{print $4}' | cut -d/ -f1
    ip -4 -o addr show docker0 2>/dev/null | awk '{print $4}' | cut -d/ -f1
}

apply() {
    for ip in $(host_ips); do
        if ! iptables -C "$CHAIN" -s "$SUBNET" -d "$ip" -j DROP 2>/dev/null; then
            iptables -I "$CHAIN" 1 -s "$SUBNET" -d "$ip" -j DROP
            echo "blocked $SUBNET -> $ip"
        else
            echo "already blocked $SUBNET -> $ip"
        fi
    done
}

remove() {
    for ip in $(host_ips); do
        while iptables -C "$CHAIN" -s "$SUBNET" -d "$ip" -j DROP 2>/dev/null; do
            iptables -D "$CHAIN" -s "$SUBNET" -d "$ip" -j DROP
            echo "unblocked $SUBNET -> $ip"
        done
    done
}

show() {
    iptables -L "$CHAIN" -n --line-numbers
}

require_root
case "${1:-apply}" in
    apply) apply ;;
    remove) remove ;;
    show) show ;;
    *) echo "usage: $0 {apply|remove|show}" >&2; exit 2 ;;
esac
