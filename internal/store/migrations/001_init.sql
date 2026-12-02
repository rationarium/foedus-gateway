CREATE TABLE IF NOT EXISTS users (
	id           INTEGER PRIMARY KEY,
	github_id    INTEGER NOT NULL UNIQUE,
	login        TEXT NOT NULL,
	created_at   TEXT NOT NULL,
	last_seen_at TEXT NOT NULL,
	blocked_at   TEXT
);

CREATE TABLE IF NOT EXISTS tokens (
	hash         TEXT PRIMARY KEY,
	user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at   TEXT NOT NULL,
	expires_at   TEXT NOT NULL,
	last_used_at TEXT
);

CREATE TABLE IF NOT EXISTS usage (
	user_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	day      TEXT NOT NULL,
	previews INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (user_id, day)
);

CREATE TABLE IF NOT EXISTS previews (
	id         TEXT PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	source     TEXT NOT NULL,
	seed       INTEGER NOT NULL,
	created_at TEXT NOT NULL,
	expires_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS previews_expires_at ON previews (expires_at);
