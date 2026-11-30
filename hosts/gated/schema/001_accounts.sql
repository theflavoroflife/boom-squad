-- 001：L1a 身份（OVERVIEW §20.2）。player + player_auth + 会话。
--
-- 没有密码列：登录是"某个平台担保了一个外部 ID"（今天 dev，之后 steam）。

CREATE TABLE player (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY
                -- 1<<62 以上是 matchd 的 bot 账号（1<<62 | room<<8 | seat）。
                -- 真账号永远撞不上它们：这条隔离今天之前只是一句注释。
                CHECK (id < 4611686018427387904),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    banned      BOOLEAN     NOT NULL DEFAULT false
);

-- (platform, external_id) 是主键：同一个平台上的同一个人永远是同一个 player，
-- 并发首登也一样 —— 那件事由这个主键 + ON CONFLICT 保证，不由应用层的锁保证。
CREATE TABLE player_auth (
    platform     TEXT   NOT NULL,
    external_id  TEXT   NOT NULL,
    player_id    BIGINT NOT NULL REFERENCES player,
    PRIMARY KEY (platform, external_id)
);

-- 存 sha256(token)，不存 token：库被拖走了也拿不到一个活的会话。
CREATE TABLE player_session (
    token_hash  BYTEA       PRIMARY KEY,
    player_id   BIGINT      NOT NULL REFERENCES player,
    expires_at  TIMESTAMPTZ NOT NULL
);
CREATE INDEX player_session_expires ON player_session (expires_at);
