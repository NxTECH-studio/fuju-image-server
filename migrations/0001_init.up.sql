CREATE TABLE oauth_clients (
    id                   UUID PRIMARY KEY,
    client_id            TEXT NOT NULL UNIQUE,
    client_secret_hash   TEXT NOT NULL,
    name                 TEXT NOT NULL,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at           TIMESTAMPTZ
);

CREATE TABLE objects (
    id              UUID PRIMARY KEY,
    bucket          TEXT NOT NULL,
    key             TEXT NOT NULL,
    owner_id        TEXT NOT NULL,
    kind            TEXT NOT NULL,
    content_type    TEXT NOT NULL,
    content_length  BIGINT NOT NULL,
    etag            TEXT NOT NULL,
    metadata        JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_modified   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (bucket, key)
);
CREATE INDEX objects_owner_id_idx ON objects (owner_id);
CREATE INDEX objects_kind_idx     ON objects (kind);

CREATE TABLE object_variants (
    id              UUID PRIMARY KEY,
    object_id       UUID NOT NULL REFERENCES objects(id) ON DELETE CASCADE,
    variant         TEXT NOT NULL,
    bucket          TEXT NOT NULL,
    key             TEXT NOT NULL,
    width           INTEGER NOT NULL,
    height          INTEGER NOT NULL,
    content_length  BIGINT NOT NULL,
    format          TEXT NOT NULL,
    UNIQUE (bucket, key),
    UNIQUE (object_id, variant)
);
