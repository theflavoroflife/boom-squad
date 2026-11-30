-- 002：L1b 经济（OVERVIEW §20.3–§20.5）。钱包、流水、订单、真钱收据。
--
-- 不变式：对任意 (player_id, currency)，SUM(wallet_ledger.delta) == player_currency.<currency>。
-- 每一次余额变动都在同一个事务里同时写这两张表（svc/econ）。

-- §20.3 钱包：一行一玩家、一列一币种。fillfactor 70 给 HOT update 留位（§20.9 第 1 条）；
-- 热列上不建索引（第 2 条）。CHECK 是最后一道机制：应用层算错了，库也不收负余额。
CREATE TABLE player_currency (
    player_id   BIGINT PRIMARY KEY REFERENCES player,
    coins       BIGINT NOT NULL DEFAULT 0 CHECK (coins >= 0),
    gems        BIGINT NOT NULL DEFAULT 0 CHECK (gems  >= 0),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
) WITH (fillfactor = 70);

-- §20.4 流水是真相，钱包是它的物化缓存。append-only。
CREATE TABLE wallet_ledger (
    id            BIGSERIAL PRIMARY KEY,
    player_id     BIGINT NOT NULL REFERENCES player,
    currency      TEXT   NOT NULL CHECK (currency IN ('coins', 'gems')),
    delta         BIGINT NOT NULL CHECK (delta <> 0),
    balance_after BIGINT NOT NULL,
    reason        TEXT   NOT NULL,
    ref_kind      TEXT,
    ref_id        TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX wallet_ledger_player ON wallet_ledger (player_id, created_at DESC);

-- §20.5 订单。幂等键按玩家分开：别人用过的键挡不住你。
CREATE TABLE purchase_order (
    order_id         BIGSERIAL PRIMARY KEY,
    player_id        BIGINT NOT NULL REFERENCES player,
    sku              TEXT   NOT NULL,
    price_currency   TEXT   NOT NULL CHECK (price_currency IN ('coins', 'gems')),
    price_amount     BIGINT NOT NULL CHECK (price_amount > 0),
    idempotency_key  TEXT   NOT NULL,
    status           TEXT   NOT NULL CHECK (status IN ('pending', 'done')),
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (player_id, idempotency_key)
);

-- §20.5 末段：真钱入口。平台订单号就是幂等键（收据校验在事务之外、之前）。
CREATE TABLE iap_receipt (
    platform_order_id TEXT PRIMARY KEY,
    player_id         BIGINT NOT NULL REFERENCES player,
    gems              BIGINT NOT NULL CHECK (gems > 0),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
