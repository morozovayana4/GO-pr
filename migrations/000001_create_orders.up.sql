BEGIN;

CREATE TABLE IF NOT EXISTS orders (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    total_price BIGINT NOT NULL CHECK (total_price > 0),
    status TEXT NOT NULL CHECK (status IN ('new', 'processing', 'completed', 'cancelled')),
    created_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS order_items (
    order_id BIGINT NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position > 0),
    name TEXT NOT NULL CHECK (name ~ '[^[:space:]]'),
    quantity BIGINT NOT NULL CHECK (quantity > 0),
    price BIGINT NOT NULL CHECK (price > 0),
    PRIMARY KEY (order_id, position)
);

CREATE TABLE IF NOT EXISTS order_status_history (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    order_id BIGINT NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    status TEXT NOT NULL CHECK (status IN ('new', 'processing', 'completed', 'cancelled')),
    changed_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS order_status_history_order_time_idx
    ON order_status_history (order_id, changed_at, id);

COMMIT;
