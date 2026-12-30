package store

// currentSchemaVersion is stored in SQLite's PRAGMA user_version. Wave 1 ships
// one additive baseline schema; future waves bump this constant and append
// migrations rather than editing historical DDL in place.
const currentSchemaVersion = 6

const schemaV1 = `
CREATE TABLE IF NOT EXISTS control_state (
  singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
  stream_id TEXT NOT NULL,
  epoch INTEGER NOT NULL CHECK (epoch >= 1),
  stopped INTEGER NOT NULL CHECK (stopped IN (0, 1)),
  rev INTEGER NOT NULL CHECK (rev >= 1)
);

CREATE TABLE IF NOT EXISTS missions (
  id TEXT PRIMARY KEY,
  title TEXT NOT NULL CHECK (length(title) > 0),
  workspace_key TEXT NOT NULL CHECK (length(workspace_key) > 0),
  template_ref TEXT NOT NULL,
  ledger_rev INTEGER NOT NULL DEFAULT 0 CHECK (ledger_rev >= 0),
  state TEXT NOT NULL DEFAULT 'active',
  rev INTEGER NOT NULL DEFAULT 1 CHECK (rev >= 1),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS ledger_entries (
  mission_id TEXT NOT NULL REFERENCES missions(id),
  n INTEGER NOT NULL CHECK (n > 0),
  kind TEXT NOT NULL,
  item_key TEXT NOT NULL,
  body_json TEXT NOT NULL,
  source_ref TEXT NOT NULL,
  authority TEXT NOT NULL,
  supersedes_n INTEGER,
  actor_id TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (mission_id, n)
);

CREATE TABLE IF NOT EXISTS runs (
  id TEXT PRIMARY KEY,
  mission_id TEXT NOT NULL REFERENCES missions(id),
  policy_ref TEXT NOT NULL,
  scope_ref TEXT NOT NULL,
  baseline_ref TEXT NOT NULL,
  epoch INTEGER NOT NULL CHECK (epoch >= 1),
  limits_json TEXT NOT NULL,
  turns INTEGER NOT NULL DEFAULT 0 CHECK (turns >= 0),
  handoffs INTEGER NOT NULL DEFAULT 0 CHECK (handoffs >= 0),
  attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  active_ms INTEGER NOT NULL DEFAULT 0 CHECK (active_ms >= 0),
  state TEXT NOT NULL DEFAULT 'active',
  rev INTEGER NOT NULL DEFAULT 1 CHECK (rev >= 1),
  created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
  id TEXT PRIMARY KEY,
  mission_id TEXT NOT NULL REFERENCES missions(id),
  slot TEXT NOT NULL,
  generation INTEGER NOT NULL CHECK (generation > 0),
  active INTEGER NOT NULL CHECK (active IN (0, 1)),
  actor_id TEXT NOT NULL,
  binding_ref TEXT NOT NULL,
  native_ref TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL,
  run_id TEXT NOT NULL DEFAULT '',
  active_turn_id TEXT NOT NULL DEFAULT '',
  rev INTEGER NOT NULL DEFAULT 1 CHECK (rev >= 1),
  updated_at INTEGER NOT NULL,
  UNIQUE (mission_id, slot, generation)
);

CREATE TABLE IF NOT EXISTS messages (
  id TEXT PRIMARY KEY,
  mission_id TEXT NOT NULL REFERENCES missions(id),
  run_id TEXT NOT NULL DEFAULT '',
  session_id TEXT NOT NULL DEFAULT '',
  turn_id TEXT NOT NULL DEFAULT '',
  author_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  body_json TEXT NOT NULL,
  entity_ref TEXT NOT NULL DEFAULT '',
  reply_to TEXT NOT NULL DEFAULT '',
  op_id TEXT NOT NULL,
  created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS artifacts (
  id TEXT PRIMARY KEY,
  mission_id TEXT NOT NULL REFERENCES missions(id),
  digest TEXT NOT NULL,
  bytes INTEGER NOT NULL CHECK (bytes >= 0),
  media_type TEXT NOT NULL,
  object_key TEXT NOT NULL,
  source_path TEXT NOT NULL,
  baseline_ref TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  UNIQUE (mission_id, digest)
);

CREATE TABLE IF NOT EXISTS gates (
  id TEXT PRIMARY KEY,
  mission_id TEXT NOT NULL REFERENCES missions(id),
  run_id TEXT NOT NULL REFERENCES runs(id),
  owner_session TEXT NOT NULL DEFAULT '',
  turn_id TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL,
  intent_key TEXT NOT NULL,
  subject_hash TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('pending_human', 'approved', 'rejected', 'expired', 'invalidated', 'consumed')),
  expires_at INTEGER NOT NULL DEFAULT 0,
  decider_id TEXT NOT NULL DEFAULT '',
  decision_json TEXT NOT NULL DEFAULT '',
  consumed_op TEXT,
  rev INTEGER NOT NULL DEFAULT 1 CHECK (rev >= 1),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS operations (
  id TEXT PRIMARY KEY,
  principal_id TEXT NOT NULL,
  msg_id TEXT NOT NULL,
  request_hash TEXT NOT NULL,
  kind TEXT NOT NULL,
  parent_id TEXT NOT NULL DEFAULT '',
  run_id TEXT NOT NULL DEFAULT '',
  session_id TEXT NOT NULL DEFAULT '',
  turn_id TEXT NOT NULL DEFAULT '',
  depth INTEGER NOT NULL DEFAULT 0 CHECK (depth >= 0),
  epoch INTEGER NOT NULL CHECK (epoch >= 1),
  payload_json TEXT NOT NULL,
  result_json TEXT NOT NULL,
  state TEXT NOT NULL,
  attempt INTEGER NOT NULL DEFAULT 0 CHECK (attempt >= 0),
  native_ref TEXT NOT NULL DEFAULT '',
  rev INTEGER NOT NULL DEFAULT 1 CHECK (rev >= 1),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  UNIQUE (principal_id, msg_id)
);

CREATE TABLE IF NOT EXISTS events (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  mission_id TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL,
  entity_ref TEXT NOT NULL,
  entity_rev INTEGER NOT NULL,
  op_id TEXT NOT NULL DEFAULT '',
  projection_json TEXT NOT NULL,
  at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS leases (
  workspace_key TEXT PRIMARY KEY,
  fence INTEGER NOT NULL DEFAULT 0 CHECK (fence >= 0),
  owner_session TEXT NOT NULL DEFAULT '',
  turn_id TEXT NOT NULL DEFAULT '',
  epoch INTEGER NOT NULL CHECK (epoch >= 1),
  expires_at INTEGER NOT NULL,
  state TEXT NOT NULL,
  rev INTEGER NOT NULL DEFAULT 1 CHECK (rev >= 1)
);

CREATE TABLE IF NOT EXISTS devices (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  platform TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  apns_token TEXT NOT NULL DEFAULT '',
  revoked_at INTEGER NOT NULL DEFAULT 0,
  last_seen_at INTEGER NOT NULL DEFAULT 0
);

CREATE UNIQUE INDEX IF NOT EXISTS ux_sessions_active_slot
  ON sessions(mission_id, slot) WHERE active = 1;
CREATE UNIQUE INDEX IF NOT EXISTS ux_sessions_native
  ON sessions(actor_id, native_ref) WHERE native_ref <> '';
CREATE UNIQUE INDEX IF NOT EXISTS ux_ledger_supersedes
  ON ledger_entries(mission_id, supersedes_n) WHERE supersedes_n IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS ux_gates_open_intent
  ON gates(intent_key) WHERE state IN ('pending_human', 'approved');
CREATE UNIQUE INDEX IF NOT EXISTS ux_gates_consumed_op
  ON gates(consumed_op) WHERE consumed_op IS NOT NULL;

CREATE INDEX IF NOT EXISTS ix_missions_workspace ON missions(workspace_key);
CREATE INDEX IF NOT EXISTS ix_ledger_item ON ledger_entries(mission_id, item_key, n);
CREATE INDEX IF NOT EXISTS ix_runs_mission ON runs(mission_id, created_at);
CREATE INDEX IF NOT EXISTS ix_sessions_run ON sessions(run_id);
CREATE INDEX IF NOT EXISTS ix_messages_mission_time ON messages(mission_id, created_at);
CREATE INDEX IF NOT EXISTS ix_artifacts_mission_time ON artifacts(mission_id, created_at);
CREATE INDEX IF NOT EXISTS ix_gates_mission_state ON gates(mission_id, state);
CREATE INDEX IF NOT EXISTS ix_gates_owner_session ON gates(owner_session, state);
CREATE INDEX IF NOT EXISTS ix_operations_run_turn ON operations(run_id, turn_id);
CREATE INDEX IF NOT EXISTS ix_operations_run_kind ON operations(run_id, kind, state);
CREATE INDEX IF NOT EXISTS ix_events_mission_seq ON events(mission_id, seq);
CREATE INDEX IF NOT EXISTS ix_events_entity ON events(kind, entity_ref);
`

// schemaV2 is additive only: Wave 1's historical DDL above stays untouched.
// Pairing codes are short-lived, single-use secrets, so only their SHA-256
// digests are stored.
const schemaV2 = `
CREATE TABLE IF NOT EXISTS pairings (
  code_hash TEXT PRIMARY KEY,
  expires_at INTEGER NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  platform TEXT NOT NULL DEFAULT '',
  used_at INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS ix_pairings_expires ON pairings(expires_at);
`

// schemaV3 adds the durable, customizable role table. It is purely additive:
// removing a role only drops its role_profiles row and never rewrites the
// historical messages or sessions rows.
const schemaV3 = `
CREATE TABLE IF NOT EXISTS role_profiles (
  slot TEXT PRIMARY KEY,
  display_name TEXT NOT NULL CHECK (length(display_name) > 0),
  description TEXT NOT NULL DEFAULT '',
  color_token TEXT NOT NULL DEFAULT 'blue',
  provider_kind TEXT NOT NULL DEFAULT '',
  sort_order INTEGER NOT NULL DEFAULT 0,
  enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  rev INTEGER NOT NULL DEFAULT 1 CHECK (rev >= 1),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS ix_role_profiles_order ON role_profiles(sort_order, slot);
`

// schemaV4 adds structured local workspace bindings. Provider-specific project
// anchors live behind the engine-neutral provider_hints_json object; only the
// composition layer or an execution adapter interprets its keys.
const schemaV4 = `
CREATE TABLE IF NOT EXISTS workspace_bindings (
  workspace_key TEXT PRIMARY KEY CHECK (length(workspace_key) > 0),
  primary_path TEXT NOT NULL CHECK (length(primary_path) > 0),
  extra_paths_json TEXT NOT NULL DEFAULT '[]',
  provider_hints_json TEXT NOT NULL DEFAULT '{}',
  default_permission TEXT NOT NULL DEFAULT 'readonly' CHECK (default_permission IN ('readonly', 'workspace')),
  rev INTEGER NOT NULL DEFAULT 1 CHECK (rev >= 1),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
`

// schemaV5 adds engine-neutral default execution settings to each durable
// role profile. The historical schemaV1 through schemaV4 DDL stays untouched;
// existing v4 databases keep every table and row while gaining the new
// columns with empty defaults.
const schemaV5 = `
ALTER TABLE role_profiles ADD COLUMN default_model TEXT NOT NULL DEFAULT '';
ALTER TABLE role_profiles ADD COLUMN default_reasoning_effort TEXT NOT NULL DEFAULT '';
ALTER TABLE role_profiles ADD COLUMN default_permission TEXT NOT NULL DEFAULT ''
  CHECK (default_permission IN ('', 'readonly', 'workspace', 'elevated_once'));
`

// schemaV6 adds the durable default session continuation mode to each role
// profile. The historical schemaV1 through schemaV5 DDL stays untouched;
// existing v5 databases keep every row while gaining the new column with an
// empty default (follow system default, which prefers resume).
const schemaV6 = `
ALTER TABLE role_profiles ADD COLUMN default_session_mode TEXT NOT NULL DEFAULT ''
  CHECK (default_session_mode IN ('', 'resume', 'new'));
`
