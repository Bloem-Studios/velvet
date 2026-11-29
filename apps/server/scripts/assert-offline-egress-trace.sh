#!/bin/sh
set -eu

if [ "$#" -lt 2 ]; then
	echo "usage: assert-offline-egress-trace.sh <trace-prefix> <summary-file> [allowed-address ...]" >&2
	exit 2
fi

trace_prefix=$1
summary_file=$2
shift 2
allowed_addresses="127.0.0.1 ::1 $*"

violations=$(mktemp)
trap 'rm -f "$violations"' EXIT
network_attempts=0
trace_count=0
for trace_file in "$trace_prefix".*; do
	[ -f "$trace_file" ] || continue
	trace_count=$((trace_count + 1))
	matches=$(grep -E '(connect|sendto|sendmsg|sendmmsg)\(' "$trace_file" 2>/dev/null | grep -E 'AF_INET|AF_INET6' || true)
	[ -n "$matches" ] || continue
	while IFS= read -r syscall; do
		network_attempts=$((network_attempts + 1))
		operation=$(printf '%s\n' "$syscall" | sed -n 's/.*\(connect\|sendto\|sendmsg\|sendmmsg\)(.*/\1/p')
		addresses=$(printf '%s\n' "$syscall" |
			grep -oE 'inet_addr\("[^"]*"\)|inet_pton\(AF_INET6, "[^"]*"\)' |
			sed -e 's/.*"\([^"]*\)".*/\1/' || true)
		if [ -z "$addresses" ]; then
			printf 'operation=%s destination=unparsed\n' "${operation:-network}" >>"$violations"
			continue
		fi
		for address in $addresses; do
			allowed=false
			for candidate in $allowed_addresses; do
				if [ "$address" = "$candidate" ]; then
					allowed=true
					break
				fi
			done
			if [ "$allowed" != true ]; then
				printf 'operation=%s destination=%s\n' "${operation:-network}" "$address" >>"$violations"
			fi
		done
	done <<EOF
$matches
EOF
done

if [ "$trace_count" -eq 0 ]; then
	echo "offline egress trace was not created" >&2
	exit 1
fi

attempts=$(wc -l <"$violations" | tr -d ' ')
{
	echo "Velvet offline release egress summary"
	echo "observed_network_attempts=$network_attempts"
	echo "external_network_attempts=$attempts"
	echo "allowed_network_scope=isolated-conformance-network"
	echo "trace_files=$trace_count"
} >"$summary_file"

if [ "$attempts" -ne 0 ]; then
	echo "offline release attempted disallowed network I/O:" >&2
	sed -n '1,40p' "$violations" >&2
	exit 1
fi
