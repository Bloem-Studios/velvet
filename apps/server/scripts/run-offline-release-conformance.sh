#!/bin/sh
set -eu
# Bind mounts name host paths, also when this runs in a CI job container.
. "$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)/docker-host-path.sh"

if [ "$#" -ne 3 ]; then
	echo "usage: run-offline-release-conformance.sh <server-image> <work-root> <conformance-helper>" >&2
	exit 2
fi

image=$1
work_root=$2
helper=$3
network="velvet-offline-$$"
issuer_container="velvet-offline-issuer-$$"
server_container="velvet-offline-server-$$"
# Core is Postgres only. The database runs without a network; every
# Velvet container reaches it through the socket volume alone.
postgres_container="velvet-offline-postgres-$$"
postgres_socket="velvet-offline-postgres-socket-$$"
database_dsn="host=/run/postgresql dbname=velvet user=velvet sslmode=disable"
trace_prefix="$work_root/traces/server"
summary="$work_root/offline-egress-summary.txt"
server_log="$work_root/server.log"
privacy_summary="$work_root/privacy-summary.txt"
backup_key='MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY='
trace_container=
backup_cli_container=
issuer_ip=
trace_serial=0
stage=initialization

mkdir -p "$work_root"
printf 'status=started\n' >"$summary"

cleanup() {
	exit_status=$?
	if [ -n "$backup_cli_container" ]; then
		docker rm --force "$backup_cli_container" >/dev/null 2>&1 || true
	fi
	if docker inspect "$server_container" >/dev/null 2>&1; then
		if [ "$(docker inspect --format '{{.State.Running}}' "$server_container")" = true ]; then
			docker stop --time 5 "$server_container" >/dev/null 2>&1 ||
				docker rm --force "$server_container" >/dev/null 2>&1 || true
		fi
		docker logs "$server_container" >"$server_log" 2>&1 || true
	fi
	if [ -n "$trace_container" ]; then
		./scripts/egress-trace.sh stop "$trace_container"
	fi
	if [ -n "$issuer_ip" ]; then
		./scripts/assert-offline-egress-trace.sh "$trace_prefix" "$summary" \
			"$issuer_ip" >/dev/null 2>&1 || true
	fi
	if [ "$exit_status" -ne 0 ]; then
		echo "offline conformance failed during stage: $stage" >&2
		printf 'failure_stage=%s\n' "$stage" >>"$summary"
	fi
	docker rm --force "$server_container" "$issuer_container" >/dev/null 2>&1 || true
	./scripts/socket-postgres.sh stop "$postgres_container" "$postgres_socket"
	docker network rm "$network" >/dev/null 2>&1 || true
}
trap cleanup EXIT INT TERM

for command in docker openssl jq sha256sum; do
	command -v "$command" >/dev/null || {
		echo "offline conformance requires $command" >&2
		exit 1
	}
done
[ -x "$helper" ] || {
	echo "conformance helper is not executable: $helper" >&2
	exit 1
}

mkdir -p "$work_root/issuer-certs" "$work_root/trust" "$work_root/data/instance" "$work_root/data/generated" \
	"$work_root/data/backups" "$work_root/data/exports" "$work_root/data/extensions" \
	"$work_root/data/velvet" "$work_root/gate" "$work_root/media" "$work_root/traces"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 \
	-keyout "$work_root/issuer-certs/issuer.key" -out "$work_root/issuer-certs/issuer.crt" \
	-subj '/CN=oidc' -addext 'subjectAltName=DNS:oidc' >/dev/null 2>&1
cp "$work_root/issuer-certs/issuer.crt" "$work_root/trust/ca.crt"
chmod 0600 "$work_root/issuer-certs/issuer.key"
chmod 0644 "$work_root/issuer-certs/issuer.crt" "$work_root/trust/ca.crt"
chmod 0755 "$helper"

stage=database-startup
./scripts/socket-postgres.sh start "$postgres_container" "$postgres_socket" velvet
awk '/^-- statement$/{print ";"; next} {print} END {print ";"}' internal/storage/testdata/deployment/previous-schema.sql |
	./scripts/socket-postgres.sh psql "$postgres_container" velvet
chmod -R a+rwX "$work_root/data" "$work_root/gate" "$work_root/media"

stage=fixture-generation
docker run --rm --network=none --user "$(id -u):$(id -g)" \
	--mount type=bind,src="$(docker_host_path "$work_root/media")",dst=/fixture \
	--entrypoint /opt/velvet-media/bin/ffmpeg "$image" \
	-hide_banner -loglevel error -f lavfi -i testsrc=size=640x360:rate=24 \
	-f lavfi -i sine=frequency=440:sample_rate=48000 -t 3 -c:v mpeg4 -c:a aac \
	/fixture/offline-primary.mp4
cp "$work_root/media/offline-primary.mp4" "$work_root/media/offline-copy.mp4"

stage=issuer-startup
docker network create --internal "$network" >/dev/null
docker run --detach --name "$issuer_container" --network "$network" --network-alias oidc \
	--user "$(id -u):$(id -g)" \
	--read-only --tmpfs /tmp:size=16m,mode=1777 \
	--mount type=bind,src="$(docker_host_path "$helper")",dst=/conformance,readonly \
	--mount type=bind,src="$(docker_host_path "$work_root/issuer-certs")",dst=/issuer-certs,readonly \
	--mount type=bind,src="$(docker_host_path "$work_root/gate")",dst=/gate \
	--entrypoint /conformance "$image" issuer --cert /issuer-certs/issuer.crt --key /issuer-certs/issuer.key \
	--ready-file /gate/issuer-ready >/dev/null
attempt=0
while [ "$attempt" -lt 40 ]; do
	[ -f "$work_root/gate/issuer-ready" ] && break
	sleep 0.25
	attempt=$((attempt + 1))
done
[ -f "$work_root/gate/issuer-ready" ] || {
	echo "offline OIDC issuer did not become ready" >&2
	exit 1
}
issuer_ip=$(docker inspect --format "{{(index .NetworkSettings.Networks \"$network\").IPAddress}}" "$issuer_container")

stage=server-startup
docker run --detach --name "$server_container" --network "$network" --network-alias velvet-server \
	--add-host "oidc:$issuer_ip" \
	--read-only --tmpfs /run/velvet:size=256m,mode=1777 \
	--mount type=bind,src="$(docker_host_path "$helper")",dst=/conformance,readonly \
	--mount type=bind,src="$(docker_host_path "$work_root/trust")",dst=/certs,readonly \
	--mount type=bind,src="$(docker_host_path "$work_root/data")",dst=/data \
	--mount type=bind,src="$(docker_host_path "$work_root/media")",dst=/media,readonly \
	--mount type=bind,src="$(docker_host_path "$work_root/gate")",dst=/gate \
	--mount type=volume,src="$postgres_socket",dst=/run/postgresql \
	--env VELVET_DATABASE_DRIVER=postgres \
	--env VELVET_DATABASE_DSN="$database_dsn" \
	--env VELVET_RUNTIME_DIR=/run/velvet \
	--env VELVET_PLAYBACK_RUNTIME_DIR=/data/generated/.playback-runtime \
	--env VELVET_BACKUP_DIR=/data/backups \
	--env VELVET_BACKUP_ENCRYPTION_KEY="$backup_key" \
	--env VELVET_MANAGED_MEDIA_ROOT=/data/velvet \
	--env VELVET_OIDC_ISSUER=https://oidc:8443 \
	--env VELVET_OIDC_CLIENT_ID=velvet-offline-conformance \
	--env SSL_CERT_FILE=/certs/ca.crt \
	--entrypoint /conformance "$image" supervise --gate /gate/start -- /velvet-server >/dev/null

start_trace() {
	trace_serial=$((trace_serial + 1))
	# A sidecar in the server's process namespace traces it (scripts/egress-trace.sh).
	trace_container=$(./scripts/egress-trace.sh start "$server_container" "$trace_prefix.$trace_serial")
	touch "$work_root/gate/start"
}

run_client() {
	command=$1
	shift
	docker run --rm --network "$network" \
		--mount type=bind,src="$(docker_host_path "$helper")",dst=/conformance,readonly \
		--mount type=bind,src="$(docker_host_path "$work_root/trust")",dst=/certs,readonly \
		--entrypoint /conformance "$image" "$command" --ca /certs/ca.crt "$@"
}

stop_server() {
	if ! docker stop --time 20 "$server_container" >/dev/null; then
		echo "offline server did not stop cleanly" >&2
		return 1
	fi
	exit_code=$(docker inspect --format '{{.State.ExitCode}}' "$server_container")
	if [ "$exit_code" -ne 0 ]; then
		echo "offline server exited with status $exit_code" >&2
		return 1
	fi
	./scripts/egress-trace.sh stop "$trace_container"
	trace_container=
}

required_workflow_string() {
	field=$1
	if ! value=$(jq -er --arg field "$field" '.[$field] | select(type == "string" and length > 0)' \
		"$work_root/workflow.json"); then
		echo "offline workflow omitted required field: $field" >&2
		return 1
	fi
	printf '%s\n' "$value"
}

restart_server() {
	rm -f "$work_root/gate/start"
	docker start "$server_container" >/dev/null
	start_trace
}

backup_serial=0
run_offline_backup() {
	output=$1
	shift
	backup_serial=$((backup_serial + 1))
	backup_cli_container="velvet-offline-backup-$$-$backup_serial"
	backup_gate="$work_root/gate/backup-$backup_serial"
	rm -f "$backup_gate"
	docker run --detach --name "$backup_cli_container" --network=none \
		--mount type=bind,src="$(docker_host_path "$helper")",dst=/conformance,readonly \
		--mount type=bind,src="$(docker_host_path "$work_root/data")",dst=/data \
		--mount type=bind,src="$(docker_host_path "$work_root/media")",dst=/media,readonly \
		--mount type=bind,src="$(docker_host_path "$work_root/gate")",dst=/gate \
		--mount type=volume,src="$postgres_socket",dst=/run/postgresql \
		--env VELVET_DATABASE_DRIVER=postgres \
		--env VELVET_DATABASE_DSN="$database_dsn" \
		--env VELVET_BACKUP_DIR=/data/backups \
		--env VELVET_BACKUP_ENCRYPTION_KEY="$backup_key" \
		--env VELVET_MANAGED_MEDIA_ROOT=/data/velvet \
		--entrypoint /conformance "$image" supervise --gate "/gate/backup-$backup_serial" \
		-- /velvet-server backup "$@" >/dev/null
	# Backup and restore execute in Docker's network-none namespace. Assert that
	# immutable runtime boundary before releasing the command instead of racing a
	# ptrace attach against a deliberately short-lived CLI process.
	backup_network_mode=$(docker inspect --format '{{.HostConfig.NetworkMode}}' "$backup_cli_container")
	if [ "$backup_network_mode" != none ]; then
		echo "offline backup command was not network-isolated" >&2
		return 1
	fi
	touch "$backup_gate"
	status=$(docker wait "$backup_cli_container")
	docker logs "$backup_cli_container" >"$output" 2>&1
	docker rm "$backup_cli_container" >/dev/null
	backup_cli_container=
	if [ "$status" -ne 0 ]; then
		echo "offline backup command failed:" >&2
		tail -n 40 "$output" >&2
		return 1
	fi
}

stage=server-trace-startup
start_trace
stage=private-workflow
media_fingerprint=$(sha256sum "$work_root/media/offline-primary.mp4" | cut -d' ' -f1)
run_client workflow --sensitive "$backup_key" --sensitive "$media_fingerprint" >"$work_root/workflow.json"
stage=private-workflow-validation
library_id=$(required_workflow_string libraryId)
source_id=$(required_workflow_string sourceId)
scan_id=$(required_workflow_string scanId)
scene_id=$(required_workflow_string sceneId)
blob_id=$(required_workflow_string blobId)
asset_id=$(required_workflow_string assetId)
asset_job_id=$(required_workflow_string assetJobId)
playback_session_id=$(required_workflow_string playbackSessionId)
provider_id=$(required_workflow_string providerId)
provider_job_id=$(required_workflow_string providerJobId)

stage=server-stop-after-workflow
stop_server
dump_generated_assets() {
	./scripts/socket-postgres.sh psql "$postgres_container" velvet -Atc \
		"SELECT row_to_json(a)::text FROM generated_assets a ORDER BY id" >"$1"
}
dump_generated_assets "$work_root/assets-before-backup.txt"
stage=backup-create-command
run_offline_backup "$work_root/backup.json" create "$library_id" --encrypt
dump_generated_assets "$work_root/assets-after-backup.txt"
stage=backup-create-response
backup_id=$(jq -er '.ID' "$work_root/backup.json")
artifact_name=$(jq -er '.ArtifactName' "$work_root/backup.json")
jq -e '.Encrypted == true' "$work_root/backup.json" >/dev/null
stage=backup-create-artifact
backup_marker=$(docker run --rm --network=none \
	--mount type=bind,src="$(docker_host_path "$helper")",dst=/conformance,readonly \
	--mount type=bind,src="$(docker_host_path "$work_root/data")",dst=/data,readonly \
	--entrypoint /conformance "$image" backup-marker "$artifact_name")
if [ "$backup_marker" != VBE1 ]; then
	echo "offline encrypted backup omitted its format marker" >&2
	exit 1
fi

stage=restore-proof-source-removal
docker run --rm --network=none \
	--mount type=bind,src="$(docker_host_path "$helper")",dst=/conformance,readonly \
	--mount type=bind,src="$(docker_host_path "$work_root/data")",dst=/data \
	--mount type=volume,src="$postgres_socket",dst=/run/postgresql \
	--entrypoint /conformance "$image" remove-source-for-restore-proof \
	--database-dsn "$database_dsn" \
	--library-id "$library_id" --source-id "$source_id" --asset-id "$asset_id" \
	--playback-session-id "$playback_session_id" >/dev/null

stage=restore-plan
run_offline_backup "$work_root/restore-plan.json" plan "$library_id" "$backup_id"
restore_id=$(jq -er '.restoreId' "$work_root/restore-plan.json")
confirmation=$(jq -er '.confirmation' "$work_root/restore-plan.json")
if [ "$(jq '.conflicts | length' "$work_root/restore-plan.json")" -ne 0 ]; then
	echo "offline restore plan has conflicts: $(jq -c '.conflicts' "$work_root/restore-plan.json")" >&2
	dump_generated_assets "$work_root/assets-before-plan.txt"
	echo "generated_assets, before vs after backup:" >&2
	diff "$work_root/assets-before-backup.txt" "$work_root/assets-after-backup.txt" | head -c 4000 >&2 || true
	echo "generated_assets, after backup vs before plan:" >&2
	diff "$work_root/assets-after-backup.txt" "$work_root/assets-before-plan.txt" | head -c 4000 >&2 || true
	exit 1
fi
stage=restore-apply
run_offline_backup "$work_root/restore-result.json" apply "$library_id" "$restore_id" "$confirmation"

stage=restart-after-restore
restart_server
stage=restored-state-verification
run_client verify --library-id "$library_id" --source-id "$source_id" \
	--sensitive "$backup_key" --sensitive "$media_fingerprint" \
	--sensitive "$source_id" --sensitive "$scan_id" --sensitive "$scene_id" --sensitive "$blob_id" \
	--sensitive "$asset_id" --sensitive "$asset_job_id" --sensitive "$playback_session_id" \
	--sensitive "$provider_id" --sensitive "$provider_job_id" --sensitive "$backup_id" \
	--sensitive "$restore_id" >"$work_root/verify.json"
stage=final-server-stop
stop_server

stage=privacy-validation
docker logs "$server_container" >"$server_log" 2>&1
for sentinel in 'Offline Release Conformance' 'Offline denied provider' 'forbidden.invalid' \
	offline-primary.mp4 offline-copy.mp4 offline-release-admin /media \
	"$backup_key" "$library_id" "$source_id" "$scan_id" "$scene_id" "$blob_id" "$asset_id" \
	"$asset_job_id" "$playback_session_id" "$provider_id" "$provider_job_id" "$backup_id" \
	"$restore_id" "$media_fingerprint"; do
	if grep -F "$sentinel" "$server_log" >/dev/null; then
		echo "server log disclosed a conformance sentinel" >&2
		exit 1
	fi
done
{
	echo 'server_log_sensitive_sentinel_matches=0'
	echo 'diagnostic_sensitive_sentinel_matches=0'
	echo 'request_logging=route-template-only'
} >"$privacy_summary"

stage=offline-egress-validation
./scripts/assert-offline-egress-trace.sh "$trace_prefix" "$summary" "$issuer_ip"

stage=result-publication
jq -n '{status:"passed",setup:true,scan:true,localIdentification:true,browse:true,playback:true,generatedAsset:true,backupRestore:true,upgrade:true}' \
	>"$work_root/result.json"
