package store

const schemaSQL = `
CREATE TABLE IF NOT EXISTS orders (
    id                TEXT PRIMARY KEY,
    source            TEXT NOT NULL DEFAULT 'web',
    group_openid      TEXT NOT NULL DEFAULT '',
    customer_name     TEXT NOT NULL,
    customer_contact  TEXT NOT NULL DEFAULT '',
    owner_phone       TEXT NOT NULL DEFAULT '',
    track_token       TEXT NOT NULL UNIQUE,
    assignee          TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL DEFAULT 'pending'
                      CHECK (status IN ('pending', 'doing', 'done', 'cancelled')),
    total_cents       INTEGER NOT NULL DEFAULT 0 CHECK (total_cents >= 0),
    note              TEXT NOT NULL DEFAULT '',
    customer_note     TEXT NOT NULL DEFAULT '',
    due_date          TEXT NOT NULL DEFAULT '',
    quoted_at         TEXT NOT NULL DEFAULT '',
    created_by        TEXT NOT NULL DEFAULT '',
    created_by_name   TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL,
    completed_at      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_orders_created ON orders (created_at);
CREATE INDEX IF NOT EXISTS idx_orders_status ON orders (status);

CREATE TABLE IF NOT EXISTS order_items (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    order_id         TEXT NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    name             TEXT NOT NULL,
    spec             TEXT NOT NULL DEFAULT '',
    qty              REAL NOT NULL CHECK (qty > 0),
    unit             TEXT NOT NULL DEFAULT '',
    unit_price_cents INTEGER,
    position         INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_items_order ON order_items (order_id);

CREATE TABLE IF NOT EXISTS payments (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    order_id     TEXT NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    amount_cents INTEGER NOT NULL,
    method       TEXT NOT NULL DEFAULT '',
    note         TEXT NOT NULL DEFAULT '',
    paid_at      TEXT NOT NULL,
    created_by   TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_payments_order ON payments (order_id);

CREATE TABLE IF NOT EXISTS attachments (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    order_id            TEXT NOT NULL DEFAULT '',
    conversation_id     INTEGER NOT NULL DEFAULT 0,
    filename            TEXT NOT NULL,
    content_type        TEXT NOT NULL DEFAULT '',
    size_bytes          INTEGER NOT NULL DEFAULT 0,
    sha256              TEXT NOT NULL,
    local_path          TEXT NOT NULL,
    source_url          TEXT NOT NULL DEFAULT '',
    uploaded_by         TEXT NOT NULL DEFAULT '',
    visible_to_customer INTEGER NOT NULL DEFAULT 1,
    created_at          TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_attachments_order_hash
    ON attachments (order_id, sha256) WHERE order_id != '';
CREATE INDEX IF NOT EXISTS idx_attachments_conv ON attachments (conversation_id);

CREATE TABLE IF NOT EXISTS audit_log (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    order_id   TEXT NOT NULL DEFAULT '',
    action     TEXT NOT NULL,
    detail     TEXT NOT NULL DEFAULT '',
    actor      TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_order ON audit_log (order_id, id);

CREATE TABLE IF NOT EXISTS visitors (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    sid_hash   TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL,
    last_seen  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS conversations (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    token            TEXT NOT NULL UNIQUE,
    visitor_id       INTEGER NOT NULL,
    status           TEXT NOT NULL DEFAULT 'ai'
                     CHECK (status IN ('ai', 'waiting', 'assigned', 'closed')),
    assigned_openid  TEXT NOT NULL DEFAULT '',
    order_id         TEXT NOT NULL DEFAULT '',
    summary          TEXT NOT NULL DEFAULT '',
    ai_enabled       INTEGER NOT NULL DEFAULT 1,
    created_at       TEXT NOT NULL,
    last_msg_at      TEXT NOT NULL,
    closed_at        TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_conv_status ON conversations (status, last_msg_at);

CREATE TABLE IF NOT EXISTS messages (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    conversation_id INTEGER NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    role            TEXT NOT NULL CHECK (role IN ('visitor', 'ai', 'staff', 'system')),
    content         TEXT NOT NULL,
    attachment_id   INTEGER NOT NULL DEFAULT 0,
    author_label    TEXT NOT NULL DEFAULT '',
    client_msg_id   TEXT NOT NULL DEFAULT '',
    meta_json       TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    UNIQUE (conversation_id, client_msg_id)
);
CREATE INDEX IF NOT EXISTS idx_messages_conv ON messages (conversation_id, id);

CREATE TABLE IF NOT EXISTS events_seen (
    key         TEXT PRIMARY KEY,
    received_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS qq_outbox (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    kind            TEXT NOT NULL,
    conversation_id INTEGER NOT NULL DEFAULT 0,
    payload_json    TEXT NOT NULL DEFAULT '{}',
    created_at      TEXT NOT NULL,
    sent_at         TEXT NOT NULL DEFAULT '',
    attempts        INTEGER NOT NULL DEFAULT 0,
    last_error      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_outbox_pending ON qq_outbox (sent_at);
`
