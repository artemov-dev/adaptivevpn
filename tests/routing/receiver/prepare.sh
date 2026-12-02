#!/bin/sh
set -eu

if [ "$#" -ne 2 ] || [ "$(id -u)" -ne 0 ]; then
    echo 'Usage: as root inside the private receiver, pass the Direct and Tunnel MAC addresses.' >&2
    exit 1
fi

find_device() {
    for path in /sys/class/net/*; do
        if [ "$(cat "$path/address")" = "$1" ]; then
            basename "$path"
            return
        fi
    done
    return 1
}

configure_device() {
    ip link set dev "$1" up
    ip -4 addr replace "$2" dev "$1"
    ip -4 addr replace "$3" dev "$1"
    sysctl -w "net.ipv4.conf.$1.arp_ignore=1" >/dev/null
}

direct=$(find_device "$1")
tunnel=$(find_device "$2")
if [ "$direct" = "$tunnel" ] || [ -n "$(ip -4 route show default)" ]; then
    echo 'Expected two distinct lab interfaces and no IPv4 default route.' >&2
    exit 1
fi

configure_device "$direct" 192.0.2.1/30 2.56.24.1/32
configure_device "$tunnel" 198.51.100.1/30 203.0.113.53/32

pidfile=/tmp/avp-traffic.pid
logfile=/tmp/avp-traffic.log
if [ -f "$pidfile" ] && kill -0 "$(cat "$pidfile")" 2>/dev/null; then
    echo 'A lab receiver is already listening.' >&2
    exit 1
fi

cp "$(dirname "$0")/receiver" /tmp/avp-traffic-receiver
chmod 755 /tmp/avp-traffic-receiver
/tmp/avp-traffic-receiver "$direct" "$tunnel" </dev/null >"$logfile" 2>&1 &
pid=$!
echo "$pid" >"$pidfile"
sleep 1
cat "$logfile"
kill -0 "$pid"
