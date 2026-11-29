package extensionvector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	sqlitevec "github.com/asg017/sqlite-vec-go-bindings/ncruces"
)

const (
	vectorSnapshotVersion     = "extension-vector-snapshot-v1"
	maximumSnapshotReferences = 300_000
	maximumSnapshotBytes      = 512 << 20
)

type namespaceSnapshot struct {
	Version string          `json:"version"`
	Models  []modelSnapshot `json:"models"`
}

type modelSnapshot struct {
	Model      Model       `json:"model"`
	References []Reference `json:"references"`
}

type snapshotBoundWriter struct {
	destination io.Writer
	written     int64
}

func (writer *snapshotBoundWriter) Write(payload []byte) (int, error) {
	if int64(len(payload)) > maximumSnapshotBytes-writer.written {
		return 0, ErrInvalid
	}
	written, err := writer.destination.Write(payload)
	writer.written += int64(written)
	return written, err
}

func (store *SQLiteStore) ExportNamespace(ctx context.Context, namespace string, destination io.Writer) error {
	if err := store.Prepare(ctx, namespace); err != nil {
		return err
	}
	database, err := store.database(namespace)
	if err != nil {
		return err
	}
	rows, err := database.QueryContext(ctx, `SELECT name,version,recipe,dimension FROM vector_models ORDER BY model_key`)
	if err != nil {
		return err
	}
	models := []modelSnapshot{}
	for rows.Next() {
		var item modelSnapshot
		if err := rows.Scan(&item.Model.Name, &item.Model.Version, &item.Model.Recipe, &item.Model.Dimension); err != nil ||
			!validModel(item.Model) {
			_ = rows.Close()
			return ErrInvalid
		}
		models = append(models, item)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	return writeNamespaceSnapshot(destination, models, func(model Model, emit func(Reference) error) error {
		rows, err := database.QueryContext(ctx, `SELECT reference_id,performer_id,embedding FROM vector_references
			WHERE model_key=? AND tombstoned=0 ORDER BY reference_id`, modelKey(model))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var reference Reference
			var encoded []byte
			if err := rows.Scan(&reference.ID, &reference.PerformerID, &encoded); err != nil {
				return err
			}
			reference.Vector, err = decodeVector(encoded, model.Dimension)
			if err != nil {
				return err
			}
			if err := emit(reference); err != nil {
				return err
			}
		}
		return rows.Err()
	})
}

func (store *PostgresStore) ExportNamespace(ctx context.Context, namespace string, destination io.Writer) error {
	if !validNamespace(namespace) {
		return ErrInvalid
	}
	var exists bool
	if err := store.db.QueryRowContext(ctx, `SELECT to_regclass('`+postgresVectorSchema+`.models') IS NOT NULL`).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return json.NewEncoder(&snapshotBoundWriter{destination: destination}).Encode(
			namespaceSnapshot{Version: vectorSnapshotVersion, Models: []modelSnapshot{}})
	}
	rows, err := store.db.QueryContext(ctx, `SELECT name,version,recipe,dimension FROM `+postgresVectorSchema+
		`.models WHERE extension_id=$1 ORDER BY model_key`, namespace)
	if err != nil {
		return err
	}
	models := []modelSnapshot{}
	for rows.Next() {
		var item modelSnapshot
		if err := rows.Scan(&item.Model.Name, &item.Model.Version, &item.Model.Recipe, &item.Model.Dimension); err != nil ||
			!validModel(item.Model) {
			_ = rows.Close()
			return ErrInvalid
		}
		models = append(models, item)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	return writeNamespaceSnapshot(destination, models, func(model Model, emit func(Reference) error) error {
		table, key := postgresDimensionTable(model.Dimension), modelKey(model)
		rows, err := store.db.QueryContext(ctx, `SELECT reference_id,performer_id,embedding::text FROM `+table+
			` WHERE extension_id=$1 AND model_key=$2 AND tombstoned=FALSE ORDER BY reference_id`, namespace, key)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var reference Reference
			var encoded string
			if err := rows.Scan(&reference.ID, &reference.PerformerID, &encoded); err != nil {
				return err
			}
			reference.Vector, err = decodePostgresVector(encoded, model.Dimension)
			if err != nil {
				return err
			}
			if err := emit(reference); err != nil {
				return err
			}
		}
		return rows.Err()
	})
}

func writeNamespaceSnapshot(destination io.Writer, models []modelSnapshot,
	iterate func(Model, func(Reference) error) error) error {
	writer := &snapshotBoundWriter{destination: destination}
	write := func(payload []byte) error {
		_, err := writer.Write(payload)
		return err
	}
	if err := write([]byte(`{"version":"` + vectorSnapshotVersion + `","models":[`)); err != nil {
		return err
	}
	total := 0
	for index, item := range models {
		if index != 0 {
			if err := write([]byte(",")); err != nil {
				return err
			}
		}
		modelPayload, err := json.Marshal(item.Model)
		if err != nil || !validModel(item.Model) {
			return ErrInvalid
		}
		if err := write(append(append([]byte(`{"model":`), modelPayload...), []byte(`,"references":[`)...)); err != nil {
			return err
		}
		first := true
		err = iterate(item.Model, func(reference Reference) error {
			total++
			if total > maximumSnapshotReferences || !safeIdentifier.MatchString(reference.ID) ||
				!safeIdentifier.MatchString(reference.PerformerID) || !validVector(reference.Vector, item.Model.Dimension) {
				return ErrInvalid
			}
			if !first {
				if err := write([]byte(",")); err != nil {
					return err
				}
			}
			first = false
			payload, err := json.Marshal(reference)
			if err != nil {
				return err
			}
			return write(payload)
		})
		if err != nil {
			return err
		}
		if err := write([]byte(`]}`)); err != nil {
			return err
		}
	}
	return write([]byte(`]}`))
}

func decodePostgresVector(value string, dimension int) ([]float32, error) {
	var vector []float32
	if json.Unmarshal([]byte(value), &vector) != nil || !validVector(vector, dimension) {
		return nil, ErrInvalid
	}
	return vector, nil
}

func (store *SQLiteStore) ImportNamespace(ctx context.Context, namespace string, source io.Reader) error {
	if err := store.Prepare(ctx, namespace); err != nil {
		return err
	}
	database, err := store.database(namespace)
	if err != nil {
		return err
	}
	transaction, err := database.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin extension vector restore: %w", err)
	}
	defer transaction.Rollback()
	if _, err := transaction.ExecContext(ctx, `DELETE FROM vector_references`); err != nil {
		return fmt.Errorf("clear extension vector references: %w", err)
	}
	if _, err := transaction.ExecContext(ctx, `DELETE FROM vector_models`); err != nil {
		return fmt.Errorf("clear extension vector models: %w", err)
	}
	var current Model
	performers := map[string]struct{}{}
	err = decodeNamespaceSnapshotStream(namespace, source, func(model Model) error {
		current, performers = model, map[string]struct{}{}
		key := modelKey(model)
		if _, err := transaction.ExecContext(ctx, `INSERT INTO vector_models(model_key,name,version,recipe,dimension)
			VALUES(?,?,?,?,?)`, key, model.Name, model.Version, model.Recipe, model.Dimension); err != nil {
			return fmt.Errorf("restore extension vector model: %w", err)
		}
		return nil
	}, func(reference Reference) error {
		encoded, _ := sqlitevec.SerializeFloat32(reference.Vector)
		if _, err := transaction.ExecContext(ctx, `INSERT INTO vector_references
				(model_key,reference_id,performer_id,embedding,tombstoned) VALUES(?,?,?,?,0)`,
			modelKey(current), reference.ID, reference.PerformerID, encoded); err != nil {
			return fmt.Errorf("restore extension vector reference: %w", err)
		}
		performers[reference.PerformerID] = struct{}{}
		return nil
	}, func() error {
		for performerID := range performers {
			if err := rebuildCentroid(ctx, transaction, modelKey(current), performerID, current.Dimension); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("commit extension vector restore: %w", err)
	}
	return nil
}

func (store *PostgresStore) ImportNamespace(ctx context.Context, namespace string, source io.Reader) error {
	if err := store.Prepare(ctx, namespace); err != nil {
		return err
	}
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin pgvector restore: %w", err)
	}
	defer transaction.Rollback()
	rows, err := transaction.QueryContext(ctx, `SELECT DISTINCT dimension FROM `+postgresVectorSchema+
		`.models WHERE extension_id=$1`, namespace)
	if err != nil {
		return fmt.Errorf("list previous pgvector dimensions: %w", err)
	}
	dimensions := map[int]struct{}{}
	for rows.Next() {
		var dimension int
		if err := rows.Scan(&dimension); err != nil || dimension < 1 || dimension > 1024 {
			_ = rows.Close()
			return ErrInvalid
		}
		dimensions[dimension] = struct{}{}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for dimension := range dimensions {
		if _, err := transaction.ExecContext(ctx, `DELETE FROM `+postgresDimensionTable(dimension)+
			` WHERE extension_id=$1`, namespace); err != nil {
			return fmt.Errorf("clear extension pgvector references: %w", err)
		}
	}
	if _, err := transaction.ExecContext(ctx, `DELETE FROM `+postgresVectorSchema+`.models WHERE extension_id=$1`, namespace); err != nil {
		return fmt.Errorf("clear extension pgvector models: %w", err)
	}
	var current Model
	var table string
	performers := map[string]struct{}{}
	preparedDimensions := map[int]struct{}{}
	preparedIndexes := map[string]struct{}{}
	err = decodeNamespaceSnapshotStream(namespace, source, func(model Model) error {
		current, table, performers = model, postgresDimensionTable(model.Dimension), map[string]struct{}{}
		if _, ready := preparedDimensions[model.Dimension]; !ready {
			statements := []string{
				`CREATE TABLE IF NOT EXISTS ` + table + ` (
					extension_id VARCHAR(160) NOT NULL,model_key VARCHAR(64) NOT NULL,reference_id VARCHAR(160) NOT NULL,
					performer_id VARCHAR(160) NOT NULL,embedding vector(` + strconv.Itoa(model.Dimension) + `) NOT NULL,
					tombstoned BOOLEAN NOT NULL DEFAULT FALSE,PRIMARY KEY(extension_id,model_key,reference_id))`,
				`CREATE INDEX IF NOT EXISTS extension_vectors_` + strconv.Itoa(model.Dimension) + `_performer_idx ON ` + table +
					`(extension_id,model_key,performer_id,tombstoned)`,
			}
			for _, statement := range statements {
				if _, err := transaction.ExecContext(ctx, statement); err != nil {
					return fmt.Errorf("initialize restored pgvector dimension %d: %w", model.Dimension, err)
				}
			}
			preparedDimensions[model.Dimension] = struct{}{}
		}
		key := modelKey(model)
		cacheKey := namespace + "\x00" + key
		if _, ready := preparedIndexes[cacheKey]; !ready {
			statement := `CREATE INDEX IF NOT EXISTS ` + postgresModelIndexName(namespace, key) + ` ON ` + table +
				` USING hnsw (embedding vector_cosine_ops) WHERE extension_id='` + postgresLiteral(namespace) +
				`' AND model_key='` + postgresLiteral(key) + `'`
			if _, err := transaction.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("initialize restored model-versioned pgvector index: %w", err)
			}
			preparedIndexes[cacheKey] = struct{}{}
		}
		if _, cleared := dimensions[model.Dimension]; !cleared {
			if _, err := transaction.ExecContext(ctx, `DELETE FROM `+table+` WHERE extension_id=$1`, namespace); err != nil {
				return fmt.Errorf("clear extension pgvector references: %w", err)
			}
			dimensions[model.Dimension] = struct{}{}
		}
		if _, err := transaction.ExecContext(ctx, `INSERT INTO `+postgresVectorSchema+`.models
			(extension_id,model_key,name,version,recipe,dimension) VALUES($1,$2,$3,$4,$5,$6)`,
			namespace, key, model.Name, model.Version, model.Recipe, model.Dimension); err != nil {
			return fmt.Errorf("restore pgvector model: %w", err)
		}
		return nil
	}, func(reference Reference) error {
		if _, err := transaction.ExecContext(ctx, `INSERT INTO `+table+
			`(extension_id,model_key,reference_id,performer_id,embedding,tombstoned)
				VALUES($1,$2,$3,$4,$5::vector,FALSE)`, namespace, modelKey(current), reference.ID,
			reference.PerformerID, postgresVector(reference.Vector)); err != nil {
			return fmt.Errorf("restore pgvector reference: %w", err)
		}
		performers[reference.PerformerID] = struct{}{}
		return nil
	}, func() error {
		for performerID := range performers {
			if err := rebuildPostgresCentroid(ctx, transaction, table, namespace, modelKey(current), performerID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("commit pgvector restore: %w", err)
	}
	store.mu.Lock()
	for dimension := range preparedDimensions {
		store.tables[dimension] = struct{}{}
	}
	for cacheKey := range preparedIndexes {
		store.indexes[cacheKey] = struct{}{}
	}
	store.mu.Unlock()
	return nil
}

func decodeNamespaceSnapshotStream(namespace string, source io.Reader, beginModel func(Model) error,
	reference func(Reference) error, endModel func() error) error {
	if !validNamespace(namespace) {
		return ErrInvalid
	}
	limited := &io.LimitedReader{R: source, N: maximumSnapshotBytes + 1}
	decoder := json.NewDecoder(limited)
	open, err := decoder.Token()
	if err != nil || open != json.Delim('{') {
		return ErrInvalid
	}
	key, err := decoder.Token()
	if err != nil || key != "version" {
		return ErrInvalid
	}
	var version string
	if decoder.Decode(&version) != nil || version != vectorSnapshotVersion {
		return ErrInvalid
	}
	key, err = decoder.Token()
	if err != nil || key != "models" {
		return ErrInvalid
	}
	open, err = decoder.Token()
	if err != nil || open != json.Delim('[') {
		return ErrInvalid
	}
	total := 0
	seenModels, seenReferences := map[string]struct{}{}, map[string]struct{}{}
	models := 0
	for decoder.More() {
		models++
		if models > 100 {
			return ErrInvalid
		}
		open, err = decoder.Token()
		if err != nil || open != json.Delim('{') {
			return ErrInvalid
		}
		key, err = decoder.Token()
		if err != nil || key != "model" {
			return ErrInvalid
		}
		var model Model
		if decoder.Decode(&model) != nil || !validModel(model) {
			return ErrInvalid
		}
		modelIdentity := modelKey(model)
		if _, duplicate := seenModels[modelIdentity]; duplicate {
			return ErrInvalid
		}
		seenModels[modelIdentity] = struct{}{}
		if err := beginModel(model); err != nil {
			return err
		}
		key, err = decoder.Token()
		if err != nil || key != "references" {
			return ErrInvalid
		}
		open, err = decoder.Token()
		if err != nil || open != json.Delim('[') {
			return ErrInvalid
		}
		for decoder.More() {
			var item Reference
			if decoder.Decode(&item) != nil {
				return ErrInvalid
			}
			identity := modelIdentity + "\x00" + item.ID
			if _, duplicate := seenReferences[identity]; duplicate || !safeIdentifier.MatchString(item.ID) ||
				!safeIdentifier.MatchString(item.PerformerID) || !validVector(item.Vector, model.Dimension) {
				return ErrInvalid
			}
			seenReferences[identity] = struct{}{}
			total++
			if total > maximumSnapshotReferences {
				return ErrInvalid
			}
			if err := reference(item); err != nil {
				return err
			}
		}
		if close, err := decoder.Token(); err != nil || close != json.Delim(']') {
			return ErrInvalid
		}
		if close, err := decoder.Token(); err != nil || close != json.Delim('}') {
			return ErrInvalid
		}
		if err := endModel(); err != nil {
			return err
		}
	}
	if close, err := decoder.Token(); err != nil || close != json.Delim(']') {
		return ErrInvalid
	}
	if close, err := decoder.Token(); err != nil || close != json.Delim('}') {
		return ErrInvalid
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) || limited.N <= 0 {
		return ErrInvalid
	}
	return nil
}
