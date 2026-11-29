CREATE TABLE schema_migrations (
  version BIGINT PRIMARY KEY,
  name VARCHAR(255) NOT NULL,
  applied_at VARCHAR(35) NOT NULL
)
-- statement
CREATE TABLE server_settings (
  key VARCHAR(191) PRIMARY KEY,
  value TEXT NOT NULL,
  updated_at VARCHAR(35) NOT NULL
)
-- statement
CREATE TABLE library_sources (
  id VARCHAR(36) PRIMARY KEY,
  name VARCHAR(120) NOT NULL,
  name_key VARCHAR(191) NOT NULL UNIQUE,
  kind VARCHAR(32) NOT NULL,
  locator TEXT NOT NULL,
  locator_hash VARCHAR(64) NOT NULL,
  enabled BOOLEAN NOT NULL,
  created_at VARCHAR(35) NOT NULL,
  updated_at VARCHAR(35) NOT NULL,
  UNIQUE (kind, locator_hash)
)
-- statement
CREATE INDEX library_sources_created_at_id_idx ON library_sources (created_at, id)
-- statement
CREATE TABLE libraries (
  id VARCHAR(36) PRIMARY KEY,
  name VARCHAR(120) NOT NULL,
  name_key VARCHAR(191) NOT NULL UNIQUE,
  created_at VARCHAR(35) NOT NULL,
  updated_at VARCHAR(35) NOT NULL
)
-- statement
CREATE TABLE library_source_memberships (
  library_id VARCHAR(36) NOT NULL,
  source_id VARCHAR(36) NOT NULL UNIQUE,
  PRIMARY KEY (library_id, source_id),
  FOREIGN KEY (library_id) REFERENCES libraries(id) ON DELETE CASCADE,
  FOREIGN KEY (source_id) REFERENCES library_sources(id) ON DELETE CASCADE
)
-- statement
CREATE INDEX library_source_memberships_library_id_idx ON library_source_memberships (library_id, source_id)
-- statement
INSERT INTO schema_migrations (version, name, applied_at) VALUES
  (20260809090000, 'server settings foundation', '2026-08-09T09:00:00Z'),
  (20260809091000, 'library sources', '2026-08-09T09:10:00Z'),
  (20260809092000, 'multi-source libraries', '2026-08-09T09:20:00Z')
-- statement
INSERT INTO libraries (id, name, name_key, created_at, updated_at) VALUES
  ('00000000-0000-4000-8000-000000000001', 'Main Library', 'main library', '2026-08-09T09:20:00Z', '2026-08-09T09:20:00Z')
-- statement
INSERT INTO library_sources
  (id, name, name_key, kind, locator, locator_hash, enabled, created_at, updated_at) VALUES
  ('10000000-0000-4000-8000-000000000001', 'Previous Media', 'previous media', 'filesystem', '/media/previous',
   'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', TRUE, '2026-08-09T09:20:00Z', '2026-08-09T09:20:00Z')
-- statement
INSERT INTO library_source_memberships (library_id, source_id) VALUES
  ('00000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001')
