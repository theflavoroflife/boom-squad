-- 005：等级分与逐局战绩（OVERVIEW §17.9 第 5 步、§20.2 的 player_rating / player_battle_stats）。
--
-- 两张都在结算事务里写，和发金币是同一个事务：不存在"MMR 加了但金币没加"。
-- player_rating 是一行一玩家、原地更新的热表 → fillfactor 70（§20.9）。

CREATE TABLE player_rating (
    player_id  BIGINT PRIMARY KEY REFERENCES player,
    mmr        INT    NOT NULL DEFAULT 1000,
    games      INT    NOT NULL DEFAULT 0,
    wins       INT    NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
) WITH (fillfactor = 70);

-- append-only。一局一人一行。rated = false 的局（有 bot 填席位）不动 MMR，
-- 但照样记一行：战绩是事实，排位是派生量。
CREATE TABLE player_battle_stats (
    battle_id   TEXT   NOT NULL REFERENCES battle_record,
    player_id   BIGINT NOT NULL REFERENCES player,
    seat        INT    NOT NULL,
    won         BOOLEAN NOT NULL,
    rated       BOOLEAN NOT NULL,
    mmr_before  INT    NOT NULL,
    mmr_after   INT    NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (battle_id, player_id)
);
CREATE INDEX player_battle_stats_player ON player_battle_stats (player_id, created_at DESC);
