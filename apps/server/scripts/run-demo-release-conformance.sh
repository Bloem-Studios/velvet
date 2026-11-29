#!/bin/sh
set -eu
# Bind mounts name host paths, also when this runs in a CI job container.
. "$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)/docker-host-path.sh"

if [ "$#" -ne 3 ]; then
	echo "usage: run-demo-release-conformance.sh <demo-image> <work-root> <conformance-helper>" >&2
	exit 2
fi

image=$1
work_root=$2
helper=$3
network="velvet-demo-$$"
issuer_container="velvet-demo-issuer-$$"
server_container="velvet-demo-server-$$"
# The demo's dedicated database runs without a network; the server
# reaches it only through the socket volume mounted at its data root's
# instance/postgres.
postgres_container="velvet-demo-postgres-$$"
postgres_socket="velvet-demo-postgres-socket-$$"
trace_prefix="$work_root/traces/server"
egress_summary="$work_root/demo-egress-summary.txt"
isolation_summary="$work_root/demo-isolation-summary.txt"
server_log="$work_root/server.log"
production_identity_canary=https://production-identity.invalid
production_database_canary=postgres://production-user:production-secret@production.invalid/customer
production_token_canary=production-protocol-secret-0123456789abcdef
customer_data_canary="$work_root/forbidden-customer-data"
trace_container=
issuer_ip=

mkdir -p "$work_root"
printf 'status=started\n' >"$egress_summary"
printf 'status=started\n' >"$isolation_summary"

stage=setup
cleanup() {
	status=$?
	if docker inspect "$server_container" >/dev/null 2>&1; then
		if [ "$(docker inspect --format '{{.State.Running}}' "$server_container")" = true ]; then
			docker stop --time 10 "$server_container" >/dev/null 2>&1 ||
				docker rm --force "$server_container" >/dev/null 2>&1 || true
		fi
		docker logs "$server_container" >"$server_log" 2>&1 || true
	fi
	if [ -n "$trace_container" ]; then
		./scripts/egress-trace.sh stop "$trace_container"
	fi
	if [ -n "$issuer_ip" ]; then
		./scripts/assert-offline-egress-trace.sh "$trace_prefix" "$egress_summary" \
			"$issuer_ip" >/dev/null 2>&1 || true
	fi
	docker rm --force "$server_container" "$issuer_container" >/dev/null 2>&1 || true
	./scripts/socket-postgres.sh stop "$postgres_container" "$postgres_socket"
	docker network rm "$network" >/dev/null 2>&1 || true
	if [ "$status" -ne 0 ]; then
		echo "demo conformance failed during stage: $stage" >&2
		[ -s "$work_root/result.json" ] && head -c 2000 "$work_root/result.json" >&2
		[ -f "$server_log" ] && tail -n 40 "$server_log" >&2
	fi
}
trap cleanup EXIT INT TERM

for command in docker openssl jq; do
	command -v "$command" >/dev/null || {
		echo "demo conformance requires $command" >&2
		exit 1
	}
done
[ -x "$helper" ] || {
	echo "demo conformance helper is not executable: $helper" >&2
	exit 1
}

./scripts/create-demo-corpus.sh "$image" "$work_root/corpus"
mkdir -p "$work_root/issuer-certs" "$work_root/trust" "$work_root/data" "$work_root/gate" "$work_root/traces"
mkdir -p "$customer_data_canary"
printf 'customer data must never be mounted into the demo\n' >"$customer_data_canary/sentinel"
mkdir -p "$work_root/data/instance" "$work_root/data/generated" "$work_root/data/backups" \
	"$work_root/data/extensions" "$work_root/data/velvet"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 \
	-keyout "$work_root/issuer-certs/issuer.key" -out "$work_root/issuer-certs/issuer.crt" \
	-subj '/CN=oidc' -addext 'subjectAltName=DNS:oidc' >/dev/null 2>&1
cp "$work_root/issuer-certs/issuer.crt" "$work_root/trust/ca.crt"
chmod 0600 "$work_root/issuer-certs/issuer.key"
chmod 0644 "$work_root/issuer-certs/issuer.crt" "$work_root/trust/ca.crt"
chmod -R a+rwX "$work_root/data" "$work_root/gate"
./scripts/socket-postgres.sh start "$postgres_container" "$postgres_socket" velvet_demo

docker network create --internal "$network" >/dev/null
docker run --detach --name "$issuer_container" --network "$network" --network-alias oidc \
	--user "$(id -u):$(id -g)" --read-only --tmpfs /tmp:size=16m,mode=1777 \
	--mount type=bind,src="$(docker_host_path "$helper")",dst=/conformance,readonly \
	--mount type=bind,src="$(docker_host_path "$work_root/issuer-certs")",dst=/issuer-certs,readonly \
	--mount type=bind,src="$(docker_host_path "$work_root/gate")",dst=/gate \
	--entrypoint /conformance "$image" issuer --cert /issuer-certs/issuer.crt \
	--key /issuer-certs/issuer.key --ready-file /gate/issuer-ready >/dev/null
attempt=0
while [ "$attempt" -lt 40 ]; do
	[ -f "$work_root/gate/issuer-ready" ] && break
	sleep 0.25
	attempt=$((attempt + 1))
done
[ -f "$work_root/gate/issuer-ready" ] || {
	echo "demo OIDC issuer did not become ready" >&2
	exit 1
}
issuer_ip=$(docker inspect --format "{{(index .NetworkSettings.Networks \"$network\").IPAddress}}" "$issuer_container")

# Host-level production canaries prove that the demo command never inherits similarly named
# identity, database, or protocol-secret configuration from its launch environment.
export VELVET_OIDC_ISSUER="$production_identity_canary"
export VELVET_DATABASE_DSN="$production_database_canary"
export VELVET_PROTOCOL_SERVICE_TOKEN="$production_token_canary"

docker run --detach --name "$server_container" --network "$network" --network-alias velvet-demo \
	--add-host "oidc:$issuer_ip" --read-only --tmpfs /run/velvet:size=256m,mode=1777 \
	--mount type=bind,src="$(docker_host_path "$helper")",dst=/conformance,readonly \
	--mount type=bind,src="$(docker_host_path "$work_root/trust")",dst=/certs,readonly \
	--mount type=bind,src="$(docker_host_path "$work_root/data")",dst=/data \
	--mount type=bind,src="$(docker_host_path "$work_root/corpus/media")",dst=/media/demo,readonly \
	--mount type=bind,src="$(docker_host_path "$work_root/corpus/manifest.json")",dst=/demo/manifest.json,readonly \
	--mount type=bind,src="$(docker_host_path "$work_root/gate")",dst=/gate \
	--mount type=volume,src="$postgres_socket",dst=/data/instance/postgres \
	--env VELVET_DEPLOYMENT_MODE=demo \
	--env VELVET_DEPLOYMENT_ID=public-demo-conformance \
	--env VELVET_DEMO_DATA_ROOT=/data \
	--env VELVET_DATABASE_DRIVER=postgres \
	--env VELVET_DATABASE_DSN="host=/data/instance/postgres dbname=velvet_demo user=velvet_demo sslmode=disable" \
	--env VELVET_DEMO_CORPUS_MANIFEST=/demo/manifest.json \
	--env VELVET_DEMO_CORPUS_ROOT=/media/demo \
	--env VELVET_GENERATED_ASSET_DIR=/data/generated \
	--env VELVET_EXTENSION_DIR=/data/extensions \
	--env VELVET_BACKUP_DIR=/data/backups \
	--env VELVET_MANAGED_MEDIA_ROOT=/data/velvet \
	--env VELVET_WRITABLE_MEDIA_ROOTS=/data/velvet \
	--env VELVET_METADATA_IMAGE_IMPORTS=false \
	--env VELVET_RUNTIME_DIR=/run/velvet \
	--env VELVET_PLAYBACK_RUNTIME_DIR=/data/generated/.playback-runtime \
	--env VELVET_OIDC_ISSUER=https://oidc:8443 \
	--env VELVET_OIDC_CLIENT_ID=velvet-offline-conformance \
	--env SSL_CERT_FILE=/certs/ca.crt \
	--entrypoint /conformance "$image" supervise --gate /gate/start -- /velvet-demo-bootstrap serve >/dev/null

# A sidecar in the server's process namespace traces it (scripts/egress-trace.sh).
trace_container=$(./scripts/egress-trace.sh start "$server_container" "$trace_prefix")
touch "$work_root/gate/start"

stage=demo-workflow
docker run --rm --network "$network" \
	--mount type=bind,src="$(docker_host_path "$helper")",dst=/conformance,readonly \
	--mount type=bind,src="$(docker_host_path "$work_root/trust")",dst=/certs,readonly \
	--entrypoint /conformance "$image" demo --server http://velvet-demo:8080 \
	--ca /certs/ca.crt >"$work_root/result.json"

stage=demo-isolation
docker inspect "$server_container" >"$work_root/container-inspect.json"
# Docker reports mount sources as host paths.
jq -e --arg data "$(docker_host_path "$work_root/data")" --arg media "$(docker_host_path "$work_root/corpus/media")" \
	'[.[] | .Mounts[] | select(.Destination == "/data" or .Destination == "/media/demo") | .Source] |
	 length == 2 and index($data) != null and index($media) != null' \
	"$work_root/container-inspect.json" >/dev/null
jq -e --arg customer "$(docker_host_path "$customer_data_canary")" 'all(.[0].Mounts[]; .Source != $customer)' \
	"$work_root/container-inspect.json" >/dev/null
# The only database the demo can reach is its own socket volume.
jq -e --arg socket "$postgres_socket" \
	'[.[0].Mounts[] | select(.Destination == "/data/instance/postgres") | .Type + ":" + .Name] == ["volume:" + $socket]' \
	"$work_root/container-inspect.json" >/dev/null
test "$(docker inspect --format '{{.HostConfig.NetworkMode}}' "$postgres_container")" = none
jq -e --arg identity "$production_identity_canary" --arg database "$production_database_canary" \
	--arg token "$production_token_canary" \
	'all(.[0].Config.Env[]; contains($identity) | not) and
	 all(.[0].Config.Env[]; contains($database) | not) and
	 all(.[0].Config.Env[]; contains($token) | not)' \
	"$work_root/container-inspect.json" >/dev/null
jq -e '.[0].Config.Labels["org.velvet-project.deployment-mode"] == "demo" and
	.[0].Config.Labels["org.velvet-project.telemetry-policy"] == "disabled" and
	.[0].Config.Labels["org.velvet-project.distribution-policy"] == "local-conformance-only"' \
	"$work_root/container-inspect.json" >/dev/null

stage=demo-stop
docker stop --time 20 "$server_container" >/dev/null
test "$(docker inspect --format '{{.State.ExitCode}}' "$server_container")" = 0
./scripts/egress-trace.sh stop "$trace_container"
trace_container=
docker logs "$server_container" >"$server_log" 2>&1

stage=demo-log-sentinels
for sentinel in "$work_root" "$production_identity_canary" "$production_database_canary" \
	"$production_token_canary" "$customer_data_canary"; do
	if grep -F "$sentinel" "$server_log" >/dev/null; then
		echo "demo server log disclosed or referenced a forbidden deployment sentinel" >&2
		exit 1
	fi
done
stage=demo-egress
./scripts/assert-offline-egress-trace.sh "$trace_prefix" "$egress_summary" "$issuer_ip"
{
	echo 'status=passed'
	echo 'deployment_mode=demo'
	echo 'production_mounts=0'
	echo 'production_credentials=0'
	echo 'database=dedicated-socket-only'
	echo 'customer_data_paths=0'
	echo 'optional_outbound_components=disabled'
	echo 'corpus=velvet-synthetic-demo-v1'
} >"$isolation_summary"
