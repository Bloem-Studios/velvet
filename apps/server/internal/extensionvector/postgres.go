package extensionvector

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/Velvet-Project/velvet-server/internal/postgresconn"
)

const postgresVectorSchema = "velvet_extension_vectors"

// PostgresStore owns the Core-controlled pgvector namespace. Extensions can
// request bounded vector operations, but never receive SQL, table names, or a
// database handle.
type PostgresStore struct {
	db       *sql.DB
	mu       sync.Mutex
	prepared map[string]struct{}
	tables   map[int]struct{}
	indexes  map[string]struct{}
}

func NewPostgresStore(dsn string) (*PostgresStore, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, ErrInvalid
	}
	database, err := postgresconn.Open(dsn)
	if err != nil {
		return nil, fmt.Errorf("open pgvector store: %w", err)
	}
	database.SetMaxOpenConns(8)
	return &PostgresStore{db: database, prepared: map[string]struct{}{}, tables: map[int]struct{}{}, indexes: map[string]struct{}{}}, nil
}

func (store *PostgresStore) Close() error {
	if store == nil || store.db == nil {
		return nil
	}
	return store.db.Close()
}

// Probe verifies the operator-installed pgvector extension without creating
// Core schemas, model tables, or plugin-owned namespaces.
func (store *PostgresStore) Probe(ctx context.Context) error {
	if store == nil || store.db == nil {
		return ErrInvalid
	}
	var installed bool
	if err := store.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM pg_extension WHERE extname='vector')`).Scan(&installed); err != nil {
		return fmt.Errorf("verify pgvector extension: %w", err)
	}
	if !installed {
		return ErrNotPrepared
	}
	return nil
}

func (store *PostgresStore) Prepare(ctx context.Context, namespace string) error {
	if store == nil || store.db == nil || !validNamespace(namespace) {
		return ErrInvalid
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, ok := store.prepared[namespace]; ok {
		return nil
	}
	if err := store.Probe(ctx); err != nil {
		return err
	}
	if _, err := store.db.ExecContext(ctx, `CREATE SCHEMA IF NOT EXISTS `+postgresVectorSchema); err != nil {
		return fmt.Errorf("create pgvector namespace: %w", err)
	}
	if _, err := store.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+postgresVectorSchema+`.models (
		extension_id VARCHAR(160) NOT NULL, model_key VARCHAR(64) NOT NULL,
		name VARCHAR(160) NOT NULL, version VARCHAR(160) NOT NULL, recipe VARCHAR(160) NOT NULL,
		dimension INTEGER NOT NULL CHECK (dimension BETWEEN 1 AND 1024),
		PRIMARY KEY(extension_id,model_key))`); err != nil {
		return fmt.Errorf("create pgvector model registry: %w", err)
	}
	if _, err := store.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+postgresVectorSchema+`.operations (
		extension_id VARCHAR(160) NOT NULL, request_id VARCHAR(160) NOT NULL,
		removed BIGINT NOT NULL, remaining BOOLEAN NOT NULL, completed_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY(extension_id,request_id))`); err != nil {
		return fmt.Errorf("create pgvector operation registry: %w", err)
	}
	store.prepared[namespace] = struct{}{}
	return nil
}

func (store *PostgresStore) DeleteNamespace(ctx context.Context, namespace string) error {
	if store == nil || store.db == nil || !validNamespace(namespace) {
		return ErrInvalid
	}
	var modelsExist bool
	if err := store.db.QueryRowContext(ctx, `SELECT to_regclass('`+postgresVectorSchema+`.models') IS NOT NULL`).Scan(&modelsExist); err != nil {
		return fmt.Errorf("inspect extension vector registry: %w", err)
	}
	if !modelsExist {
		return nil
	}
	rows, err := store.db.QueryContext(ctx, `SELECT dimension,model_key FROM `+postgresVectorSchema+`.models
		WHERE extension_id=$1`, namespace)
	if err != nil {
		return fmt.Errorf("list extension vector dimensions: %w", err)
	}
	type registeredModel struct {
		dimension int
		key       string
	}
	models := []registeredModel{}
	for rows.Next() {
		var model registeredModel
		if err := rows.Scan(&model.dimension, &model.key); err != nil || model.dimension < 1 || model.dimension > 1024 ||
			strings.TrimSpace(model.key) == "" || len(model.key) > 512 {
			_ = rows.Close()
			return ErrInvalid
		}
		models = append(models, model)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	dimensions := map[int]struct{}{}
	for _, model := range models {
		dimensions[model.dimension] = struct{}{}
	}
	for dimension := range dimensions {
		if _, err := transaction.ExecContext(ctx, `DELETE FROM `+postgresDimensionTable(dimension)+
			` WHERE extension_id=$1`, namespace); err != nil {
			return fmt.Errorf("delete extension vectors: %w", err)
		}
	}
	if _, err := transaction.ExecContext(ctx, `DELETE FROM `+postgresVectorSchema+`.models WHERE extension_id=$1`, namespace); err != nil {
		return fmt.Errorf("delete extension vector models: %w", err)
	}
	if _, err := transaction.ExecContext(ctx, `DELETE FROM `+postgresVectorSchema+`.operations WHERE extension_id=$1`, namespace); err != nil {
		return fmt.Errorf("delete extension vector operation history: %w", err)
	}
	if err := transaction.Commit(); err != nil {
		return err
	}
	for _, model := range models {
		if _, err := store.db.ExecContext(ctx, `DROP INDEX IF EXISTS `+postgresVectorSchema+`.`+
			postgresModelIndexName(namespace, model.key)); err != nil {
			return fmt.Errorf("drop extension model vector index: %w", err)
		}
	}
	store.mu.Lock()
	delete(store.prepared, namespace)
	for _, model := range models {
		delete(store.indexes, namespace+"\x00"+model.key)
	}
	store.mu.Unlock()
	return nil
}

func (store *PostgresStore) Compact(ctx context.Context, namespace, requestID string, limit int) (int64, bool, error) {
	if !validNamespace(namespace) || !safeIdentifier.MatchString(requestID) || limit < 1 || limit > 1000 {
		return 0, false, ErrInvalid
	}
	var modelsExist bool
	if err := store.db.QueryRowContext(ctx, `SELECT to_regclass('`+postgresVectorSchema+`.models') IS NOT NULL`).Scan(&modelsExist); err != nil {
		return 0, false, err
	}
	if !modelsExist {
		return 0, false, nil
	}
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer transaction.Rollback()
	var priorRemoved int64
	var priorRemaining bool
	if err := transaction.QueryRowContext(ctx, `SELECT removed,remaining FROM `+postgresVectorSchema+
		`.operations WHERE extension_id=$1 AND request_id=$2`, namespace, requestID).Scan(&priorRemoved,
		&priorRemaining); err == nil {
		return priorRemoved, priorRemaining, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	rows, err := transaction.QueryContext(ctx, `SELECT DISTINCT dimension FROM `+postgresVectorSchema+`.models WHERE extension_id=$1`, namespace)
	if err != nil {
		return 0, false, err
	}
	dimensions := []int{}
	for rows.Next() {
		var dimension int
		if err := rows.Scan(&dimension); err != nil || dimension < 1 || dimension > 1024 {
			_ = rows.Close()
			return 0, false, ErrInvalid
		}
		dimensions = append(dimensions, dimension)
	}
	if err := rows.Close(); err != nil {
		return 0, false, err
	}
	var removed int64
	remainingLimit := limit
	for _, dimension := range dimensions {
		if remainingLimit == 0 {
			break
		}
		result, err := transaction.ExecContext(ctx, `DELETE FROM `+postgresDimensionTable(dimension)+` WHERE ctid IN
			(SELECT ctid FROM `+postgresDimensionTable(dimension)+` WHERE extension_id=$1 AND tombstoned LIMIT $2)`,
			namespace, remainingLimit)
		if err != nil {
			return removed, false, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return removed, false, err
		}
		removed += count
		remainingLimit -= int(count)
	}
	remaining := false
	for _, dimension := range dimensions {
		var dimensionRemaining bool
		if err := transaction.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM `+postgresDimensionTable(dimension)+
			` WHERE extension_id=$1 AND tombstoned)`, namespace).Scan(&dimensionRemaining); err != nil {
			return removed, false, err
		}
		if dimensionRemaining {
			remaining = true
			break
		}
	}
	if _, err := transaction.ExecContext(ctx, `INSERT INTO `+postgresVectorSchema+
		`.operations(extension_id,request_id,removed,remaining) VALUES($1,$2,$3,$4)`, namespace, requestID,
		removed, remaining); err != nil {
		return 0, false, err
	}
	if _, err := transaction.ExecContext(ctx, `DELETE FROM `+postgresVectorSchema+
		`.operations WHERE extension_id=$1 AND request_id NOT IN (SELECT request_id FROM `+postgresVectorSchema+
		`.operations WHERE extension_id=$1 ORDER BY completed_at DESC,request_id DESC LIMIT 10000)`, namespace); err != nil {
		return 0, false, err
	}
	if err := transaction.Commit(); err != nil {
		return 0, false, err
	}
	return removed, remaining, nil
}

func (store *PostgresStore) UpsertReference(ctx context.Context, namespace string, model Model, reference Reference) error {
	if !validNamespace(namespace) || !validModel(model) || !safeIdentifier.MatchString(reference.ID) ||
		!safeIdentifier.MatchString(reference.PerformerID) || !validVector(reference.Vector, model.Dimension) {
		return ErrInvalid
	}
	if err := store.Prepare(ctx, namespace); err != nil {
		return err
	}
	if err := store.ensureDimension(ctx, model.Dimension); err != nil {
		return err
	}
	table := postgresDimensionTable(model.Dimension)
	if err := store.ensureModelIndex(ctx, table, namespace, modelKey(model)); err != nil {
		return err
	}
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin pgvector update: %w", err)
	}
	defer transaction.Rollback()
	key := modelKey(model)
	var previousPerformer string
	previousErr := transaction.QueryRowContext(ctx, `SELECT performer_id FROM `+table+`
		WHERE extension_id=$1 AND model_key=$2 AND reference_id=$3`, namespace, key, reference.ID).Scan(&previousPerformer)
	if previousErr != nil && !errors.Is(previousErr, sql.ErrNoRows) {
		return fmt.Errorf("resolve previous pgvector owner: %w", previousErr)
	}
	if _, err := transaction.ExecContext(ctx, `INSERT INTO `+postgresVectorSchema+`.models
		(extension_id,model_key,name,version,recipe,dimension) VALUES($1,$2,$3,$4,$5,$6)
		ON CONFLICT(extension_id,model_key) DO NOTHING`, namespace, key, model.Name, model.Version, model.Recipe, model.Dimension); err != nil {
		return fmt.Errorf("ensure pgvector model: %w", err)
	}
	if _, err := transaction.ExecContext(ctx, `INSERT INTO `+table+`
		(extension_id,model_key,reference_id,performer_id,embedding,tombstoned)
		VALUES($1,$2,$3,$4,$5::vector,FALSE) ON CONFLICT(extension_id,model_key,reference_id)
		DO UPDATE SET performer_id=EXCLUDED.performer_id,embedding=EXCLUDED.embedding,tombstoned=FALSE`,
		namespace, key, reference.ID, reference.PerformerID, postgresVector(reference.Vector)); err != nil {
		return fmt.Errorf("upsert pgvector reference: %w", err)
	}
	if err := rebuildPostgresCentroid(ctx, transaction, table, namespace, key, reference.PerformerID); err != nil {
		return err
	}
	if previousPerformer != "" && previousPerformer != reference.PerformerID {
		if err := rebuildPostgresCentroid(ctx, transaction, table, namespace, key, previousPerformer); err != nil {
			return err
		}
	}
	return transaction.Commit()
}

func (store *PostgresStore) TombstoneReference(ctx context.Context, namespace string, model Model, referenceID string) error {
	if !validNamespace(namespace) || !validModel(model) || !safeIdentifier.MatchString(referenceID) {
		return ErrInvalid
	}
	if err := store.Prepare(ctx, namespace); err != nil {
		return err
	}
	if err := store.ensureDimension(ctx, model.Dimension); err != nil {
		return err
	}
	table, key := postgresDimensionTable(model.Dimension), modelKey(model)
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	var performerID string
	err = transaction.QueryRowContext(ctx, `SELECT performer_id FROM `+table+`
		WHERE extension_id=$1 AND model_key=$2 AND reference_id=$3`, namespace, key, referenceID).Scan(&performerID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resolve pgvector reference: %w", err)
	}
	if _, err := transaction.ExecContext(ctx, `UPDATE `+table+` SET tombstoned=TRUE
		WHERE extension_id=$1 AND model_key=$2 AND reference_id=$3`, namespace, key, referenceID); err != nil {
		return fmt.Errorf("tombstone pgvector reference: %w", err)
	}
	if err := rebuildPostgresCentroid(ctx, transaction, table, namespace, key, performerID); err != nil {
		return err
	}
	return transaction.Commit()
}

func (store *PostgresStore) Search(ctx context.Context, namespace string, model Model, query []float32,
	performerLimit, resultLimit int) ([]Match, error) {
	if !validNamespace(namespace) || !validModel(model) || !validVector(query, model.Dimension) || performerLimit < 1 ||
		performerLimit > 64 || resultLimit < 1 || resultLimit > 200 {
		return nil, ErrInvalid
	}
	if err := store.Prepare(ctx, namespace); err != nil {
		return nil, err
	}
	if err := store.ensureDimension(ctx, model.Dimension); err != nil {
		return nil, err
	}
	table, key, vector := postgresDimensionTable(model.Dimension), modelKey(model), postgresVector(query)
	rows, err := store.db.QueryContext(ctx, `WITH performers AS (
		SELECT performer_id FROM `+table+` WHERE extension_id=$1 AND model_key=$2 AND reference_id=''
		ORDER BY embedding <=> $3::vector LIMIT $4)
		SELECT reference.performer_id,reference.reference_id,1-(reference.embedding <=> $3::vector) AS score
		FROM `+table+` reference JOIN performers USING(performer_id)
		WHERE reference.extension_id=$1 AND reference.model_key=$2 AND reference.reference_id<>'' AND NOT reference.tombstoned
		ORDER BY reference.embedding <=> $3::vector,reference.performer_id,reference.reference_id LIMIT $5`,
		namespace, key, vector, performerLimit, resultLimit)
	if err != nil {
		return nil, fmt.Errorf("search pgvector references: %w", err)
	}
	defer rows.Close()
	matches := make([]Match, 0, resultLimit)
	for rows.Next() {
		var item Match
		if err := rows.Scan(&item.PerformerID, &item.ReferenceID, &item.Score); err != nil ||
			!safeIdentifier.MatchString(item.PerformerID) || !safeIdentifier.MatchString(item.ReferenceID) ||
			item.Score < -1 || item.Score > 1 {
			return nil, ErrInvalid
		}
		matches = append(matches, item)
	}
	return matches, rows.Err()
}

func (store *PostgresStore) ensureDimension(ctx context.Context, dimension int) error {
	if dimension < 1 || dimension > 1024 {
		return ErrInvalid
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, ok := store.tables[dimension]; ok {
		return nil
	}
	table := postgresDimensionTable(dimension)
	statements := []string{
		`CREATE TABLE IF NOT EXISTS ` + table + ` (
			extension_id VARCHAR(160) NOT NULL,model_key VARCHAR(64) NOT NULL,reference_id VARCHAR(160) NOT NULL,
			performer_id VARCHAR(160) NOT NULL,embedding vector(` + strconv.Itoa(dimension) + `) NOT NULL,
			tombstoned BOOLEAN NOT NULL DEFAULT FALSE,PRIMARY KEY(extension_id,model_key,reference_id))`,
		`CREATE INDEX IF NOT EXISTS extension_vectors_` + strconv.Itoa(dimension) + `_performer_idx ON ` + table +
			`(extension_id,model_key,performer_id,tombstoned)`,
	}
	for _, statement := range statements {
		if _, err := store.db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("initialize pgvector dimension %d: %w", dimension, err)
		}
	}
	store.tables[dimension] = struct{}{}
	return nil
}

func (store *PostgresStore) ensureModelIndex(ctx context.Context, table, namespace, key string) error {
	cacheKey := namespace + "\x00" + key
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, ok := store.indexes[cacheKey]; ok {
		return nil
	}
	statement := `CREATE INDEX IF NOT EXISTS ` + postgresModelIndexName(namespace, key) + ` ON ` + table +
		` USING hnsw (embedding vector_cosine_ops) WHERE extension_id='` + postgresLiteral(namespace) +
		`' AND model_key='` + postgresLiteral(key) + `'`
	if _, err := store.db.ExecContext(ctx, statement); err != nil {
		return fmt.Errorf("initialize model-versioned pgvector index: %w", err)
	}
	store.indexes[cacheKey] = struct{}{}
	return nil
}

func postgresModelIndexName(namespace, key string) string {
	return "extension_vectors_" + namespaceDigest(namespace)[:12] + "_" + key[:12] + "_hnsw"
}

func postgresLiteral(value string) string { return strings.ReplaceAll(value, "'", "''") }

func postgresDimensionTable(dimension int) string {
	return postgresVectorSchema + `.vectors_` + strconv.Itoa(dimension)
}

func postgresVector(values []float32) string {
	parts := make([]string, len(values))
	for index, value := range values {
		parts[index] = strconv.FormatFloat(float64(value), 'g', -1, 32)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func rebuildPostgresCentroid(ctx context.Context, transaction *sql.Tx, table, namespace, key, performerID string) error {
	if _, err := transaction.ExecContext(ctx, `DELETE FROM `+table+`
		WHERE extension_id=$1 AND model_key=$2 AND reference_id='' AND performer_id=$3`, namespace, key, performerID); err != nil {
		return fmt.Errorf("remove pgvector centroid: %w", err)
	}
	if _, err := transaction.ExecContext(ctx, `INSERT INTO `+table+`
		(extension_id,model_key,reference_id,performer_id,embedding,tombstoned)
		SELECT $1,$2,'',$3,AVG(embedding),FALSE FROM `+table+`
		WHERE extension_id=$1 AND model_key=$2 AND performer_id=$3 AND reference_id<>'' AND NOT tombstoned
		HAVING COUNT(*)>0`, namespace, key, performerID); err != nil {
		return fmt.Errorf("rebuild pgvector centroid: %w", err)
	}
	return nil
}
