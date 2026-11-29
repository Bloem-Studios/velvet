# Sourced by scripts that bind-mount paths into containers they start.
#
#   . "$repository_root/scripts/docker-host-path.sh"
#   docker run --mount type=bind,src="$(docker_host_path "$dir")",dst=/x ...
#
# A bind mount names a path on the Docker daemon's host. CI runs these
# scripts inside a Debian job container that talks to the host's daemon
# through its socket, so a path in the job container (/__w/... on GitHub)
# is not the path the daemon sees. docker_host_path maps a path through this
# container's own mounts, as `docker inspect` reports them (the longest
# mount destination that contains it wins), and returns it unchanged when
# the script is not running in a container. Paths a bind mount needs must
# therefore lie on one of the container's mounts: CI points TMPDIR at
# $RUNNER_TEMP, which is one.

_docker_host_path_mounts=
_docker_host_path_loaded=

_docker_host_path_load() {
	_docker_host_path_loaded=1
	[ -f /.dockerenv ] || [ -n "${VELVET_IN_CONTAINER:-}" ] || return 0
	_docker_host_path_mounts=$(docker inspect --format \
		'{{range .Mounts}}{{.Destination}}{{"\t"}}{{.Source}}{{"\n"}}{{end}}' \
		"${HOSTNAME:-$(hostname)}" 2>/dev/null) || _docker_host_path_mounts=
}

docker_host_path() {
	[ -n "$_docker_host_path_loaded" ] || _docker_host_path_load
	_path=$1
	_best_destination=
	_best_source=
	_tab=$(printf '\t')
	while IFS="$_tab" read -r _destination _source; do
		[ -n "$_destination" ] || continue
		case "$_path" in
		"$_destination" | "$_destination"/*)
			if [ "${#_destination}" -gt "${#_best_destination}" ]; then
				_best_destination=$_destination
				_best_source=$_source
			fi
			;;
		esac
	done <<EOF
$_docker_host_path_mounts
EOF
	if [ -n "$_best_destination" ]; then
		printf '%s%s\n' "$_best_source" "${_path#"$_best_destination"}"
	else
		printf '%s\n' "$_path"
	fi
}
