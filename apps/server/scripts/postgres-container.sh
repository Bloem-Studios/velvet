#!/bin/sh
# Shared container setup for disposable PostgreSQL servers.

create_postgres_container() {
	pg_tmpfs_bytes=$1
	pg_image=$2
	shift 2

	if ! docker image inspect "$pg_image" >/dev/null 2>&1; then
		docker pull "$pg_image" >&2 || return
	fi
	pg_volume_paths=$(docker image inspect --format 		'{{range $path, $_ := .Config.Volumes}}{{println $path}}{{end}}' "$pg_image") || return
	# Override the image's VOLUME declarations explicitly. The path differs
	# between PostgreSQL 17 and 18. The long mount form is needed by some runtimes.
	while IFS= read -r pg_volume_path; do
		[ -n "$pg_volume_path" ] || continue
		set -- --mount "type=tmpfs,dst=$pg_volume_path,tmpfs-size=$pg_tmpfs_bytes" "$@"
	done <<EOF_MOUNTS
$pg_volume_paths
EOF_MOUNTS
	docker create "$@"
}

remove_postgres_container() {
	docker rm --force --volumes "$1" >/dev/null 2>&1 ||
		! docker container inspect "$1" >/dev/null 2>&1
}
