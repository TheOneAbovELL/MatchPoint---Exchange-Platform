-- Read models built from the engine's event stream. The engine is the
-- authority; everything here can be rebuilt by replaying from sequence 1, so
-- there are deliberately no foreign keys into the identity tables.

CREATE TABLE instruments (
    symbol           text   PRIMARY KEY,
    display_name     text   NOT NULL,
    status           text   NOT NULL CHECK (status IN ('ACTIVE', 'HALTED')),
    tick_size        bigint NOT NULL CHECK (tick_size > 0),
    min_quantity     bigint NOT NULL CHECK (min_quantity > 0),
    max_quantity     bigint NOT NULL CHECK (max_quantity >= min_quantity),
    max_price        bigint NOT NULL CHECK (max_price > 0),
    reference_price  bigint NOT NULL CHECK (reference_price > 0),
    updated_sequence bigint NOT NULL
);

CREATE TABLE orders (
    order_id           bigint      PRIMARY KEY,
    account_id         text        NOT NULL,
    instrument         text        NOT NULL,  -- may be unknown for rejected orders
    client_order_id    text        NOT NULL DEFAULT '',
    side               text        NOT NULL CHECK (side IN ('BUY', 'SELL', 'UNSPECIFIED')),
    type               text        NOT NULL CHECK (type IN ('LIMIT', 'MARKET', 'UNSPECIFIED')),
    time_in_force      text        NOT NULL CHECK (time_in_force IN ('GTC', 'IOC', 'FOK', 'GTD', 'UNSPECIFIED')),
    limit_price        bigint      NOT NULL,
    quantity           bigint      NOT NULL,
    filled_quantity    bigint      NOT NULL CHECK (filled_quantity >= 0),
    remaining_quantity bigint      NOT NULL CHECK (remaining_quantity >= 0),
    status             text        NOT NULL CHECK (status IN
        ('ACCEPTED', 'PARTIALLY_FILLED', 'FILLED', 'CANCELLED', 'REJECTED', 'EXPIRED')),
    reject_reason      text        NOT NULL DEFAULT '',
    close_reason       text        NOT NULL DEFAULT '',
    created_sequence   bigint      NOT NULL,
    updated_sequence   bigint      NOT NULL,
    created_at         timestamptz NOT NULL,
    updated_at         timestamptz NOT NULL,
    expires_at         timestamptz,
    CHECK (status = 'REJECTED' OR filled_quantity + remaining_quantity = quantity)
);
CREATE INDEX orders_account_idx ON orders (account_id, order_id DESC);
CREATE INDEX orders_account_status_idx ON orders (account_id, status, order_id DESC);

CREATE TABLE trades (
    trade_id            bigint      PRIMARY KEY,
    sequence            bigint      NOT NULL UNIQUE,
    instrument          text        NOT NULL REFERENCES instruments (symbol),
    price               bigint      NOT NULL CHECK (price > 0),
    quantity            bigint      NOT NULL CHECK (quantity > 0),
    aggressor_side      text        NOT NULL CHECK (aggressor_side IN ('BUY', 'SELL')),
    buy_order_id        bigint      NOT NULL REFERENCES orders (order_id),
    sell_order_id       bigint      NOT NULL REFERENCES orders (order_id),
    buyer_account_id    text        NOT NULL,
    seller_account_id   text        NOT NULL,
    seller_realized_pnl bigint      NOT NULL,
    executed_at         timestamptz NOT NULL,
    CHECK (buyer_account_id <> seller_account_id)
);
CREATE INDEX trades_instrument_idx ON trades (instrument, trade_id DESC);
CREATE INDEX trades_buyer_idx ON trades (buyer_account_id, trade_id DESC);
CREATE INDEX trades_seller_idx ON trades (seller_account_id, trade_id DESC);
CREATE INDEX trades_buy_order_idx ON trades (buy_order_id);
CREATE INDEX trades_sell_order_idx ON trades (sell_order_id);

-- Double-entry journal: for each sequence and asset the amounts sum to zero.
CREATE TABLE ledger_entries (
    sequence   bigint      NOT NULL,
    leg        int         NOT NULL,
    account_id text        NOT NULL,
    asset      text        NOT NULL,
    bucket     text        NOT NULL CHECK (bucket IN ('AVAILABLE', 'RESERVED')),
    amount     bigint      NOT NULL CHECK (amount <> 0),
    entry_type text        NOT NULL,
    order_id   bigint,
    trade_id   bigint,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (sequence, leg)
);
CREATE INDEX ledger_account_idx ON ledger_entries (account_id, sequence DESC, leg DESC);

CREATE TABLE balances (
    account_id       text   NOT NULL,
    asset            text   NOT NULL,
    available        bigint NOT NULL DEFAULT 0,
    reserved         bigint NOT NULL DEFAULT 0,
    updated_sequence bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (account_id, asset),
    CHECK (account_id = 'SYSTEM' OR (available >= 0 AND reserved >= 0))
);

CREATE TABLE positions (
    account_id       text   NOT NULL,
    instrument       text   NOT NULL,
    cost_basis       bigint NOT NULL DEFAULT 0 CHECK (cost_basis >= 0),
    realized_pnl     bigint NOT NULL DEFAULT 0,
    updated_sequence bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (account_id, instrument)
);

-- Last engine event reflected in the tables above.
CREATE TABLE engine_checkpoints (
    name          text        PRIMARY KEY,
    engine_id     text        NOT NULL DEFAULT '',
    last_sequence bigint      NOT NULL DEFAULT 0,
    updated_at    timestamptz NOT NULL DEFAULT now()
);
INSERT INTO engine_checkpoints (name) VALUES ('projection');
