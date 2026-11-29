.PHONY: build test vet api-compatibility sdk-generated-check sdk-check scan-baseline-smoke check check-steps

# Core is Postgres only. Targets that open a database run under
# scripts/test-postgres.sh, which reuses VELVET_TEST_POSTGRES_ADMIN_DSN when
# it is set and otherwise starts a throwaway PostgreSQL 18 (scripts/test-postgres.sh).
POSTGRES = ./scripts/test-postgres.sh run

build:
	go build ./...

# The storage package alone runs for about nine minutes against PostgreSQL, close to go test's
# default ten-minute limit for one package, so the limit is set explicitly.
test:
	$(POSTGRES) go test -timeout 20m ./...

vet:
	go vet ./...

# The scan baseline harness end to end on PostgreSQL (about 40 s). It needs
# FFmpeg and FFprobe: VELVET_FFMPEG_PATH/VELVET_FFPROBE_PATH, or on PATH.
scan-baseline-smoke:
	$(POSTGRES) env VELVET_SCAN_BASELINE_SMOKE=1 go test -count=1 -run '^TestHarnessSmoke$$' ./cmd/velvet-scan-baseline

sdk-check:
	$(POSTGRES) npm --prefix sdk/typescript run check

api-compatibility:
	./scripts/check-api-compatibility.sh

sdk-generated-check:
	npm --prefix sdk/typescript run generate
	git diff --exit-code -- sdk/typescript/src/generated
	@if [ "$${VELVET_SKIP_NATIVE_SDK_CHECK:-0}" = 1 ]; then \
		echo "Native SDK generation and fixtures run separately on the host."; \
	else \
		./scripts/check-native-sdk-generation.sh; \
	fi

# One PostgreSQL serves every step of the check.
check:
	$(POSTGRES) $(MAKE) check-steps

check-steps: test scan-baseline-smoke vet build sdk-check api-compatibility sdk-generated-check
