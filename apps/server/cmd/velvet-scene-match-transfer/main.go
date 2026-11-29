// Command velvet-scene-match-transfer previews and copies scene provider
// identities between libraries whose scenes share the same video bytes.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/jackc/pgx/v5/pgconn"
)

var errInvalidPreview = errors.New("could not read the reviewed preview JSON")

func main() {
	source := flag.String("source-library", "", "source library ID for a read-only preview")
	target := flag.String("target-library", "", "target library ID for a read-only preview")
	apply := flag.String("apply-preview", "", "apply the reviewed preview JSON file with Core stopped")
	undo := flag.String("undo-event", "", "undo this transfer with Core stopped")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "Preview writes JSON to standard output and a structured summary to standard error.")
		flag.PrintDefaults()
	}
	flag.Parse()
	preview := *apply == "" && *undo == ""
	if flag.NArg() != 0 || (*apply != "" && *undo != "") ||
		(preview && (*source == "" || *target == "")) || (!preview && (*source != "" || *target != "")) {
		flag.Usage()
		os.Exit(2)
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	dsn := strings.TrimSpace(os.Getenv("VELVET_DATABASE_DSN"))
	if dsn == "" {
		logger.Error("VELVET_DATABASE_DSN is not set")
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, dsn, *source, *target, *apply, *undo, os.Stdout, os.Stderr); err != nil {
		logFailure(logger, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, dsn, source, target, apply, undo string, output, summary io.Writer) error {
	var reviewed storage.SceneMatchTransferPreview
	if apply != "" {
		var err error
		reviewed, err = readPreview(apply)
		if err != nil {
			return err
		}
	}
	writing := apply != "" || undo != ""
	if writing {
		var err error
		dsn, err = storage.PerformerIdentityMaintenanceDSN(dsn, 0, false)
		if err != nil {
			return err
		}
	}
	database, err := storage.OpenMetadataMaintenance(ctx, dsn)
	if err != nil {
		return err
	}
	defer database.Close()

	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	if !writing {
		preview, err := database.PreviewSceneMatchTransfer(ctx, source, target)
		if err != nil {
			return err
		}
		totals := preview.Totals
		slog.New(slog.NewJSONHandler(summary, nil)).Info("scene match transfer preview",
			"pairs", totals.Pairs, "ambiguous_blobs", totals.Ambiguous, "conflicts", totals.Conflicts,
			"already_matched_scenes", totals.ScenesAlreadyMatched, "attachments", len(preview.Attachments),
			"without_refresh", totals.WithoutRefresh)
		return encoder.Encode(preview)
	}
	maintenance, err := database.BeginPerformerIdentityMaintenance(ctx)
	if err != nil {
		return err
	}
	defer maintenance.Close()
	var result storage.SceneMatchTransferResult
	if apply != "" {
		result, err = database.ApplySceneMatchTransfer(ctx, reviewed)
	} else {
		result, err = database.UndoSceneMatchTransfer(ctx, undo)
	}
	if err != nil {
		return err
	}
	return encoder.Encode(result)
}

func readPreview(path string) (storage.SceneMatchTransferPreview, error) {
	var reviewed storage.SceneMatchTransferPreview
	file, err := os.Open(path)
	if err != nil {
		return reviewed, errInvalidPreview
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&reviewed); err != nil {
		return reviewed, errInvalidPreview
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return reviewed, errInvalidPreview
	}
	return reviewed, nil
}

func logFailure(logger *slog.Logger, err error) {
	for _, known := range []error{errInvalidPreview, storage.ErrLibraryNotFound, storage.ErrSceneMatchTransferLibraries,
		storage.ErrSceneMatchTransferStale, storage.ErrSceneMatchTransferEvent, storage.ErrSceneMatchTransferUndo,
		storage.ErrPerformerIdentityMaintenanceHeld, context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, known) {
			logger.Error(known.Error())
			return
		}
	}
	var otherSessions *storage.PerformerIdentityOtherSessionsError
	var pgError *pgconn.PgError
	switch {
	case errors.As(err, &otherSessions):
		logger.Error("other database clients are connected; stop Core before applying or undoing")
	case errors.As(err, &pgError):
		logger.Error("scene match transfer database operation failed", "sqlstate", pgError.Code)
	default:
		logger.Error("scene match transfer failed; check database connectivity and schema version")
	}
}
