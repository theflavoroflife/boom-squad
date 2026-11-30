-- 003：对局记录（OVERVIEW §17.9 第 2 步 / 第 5 步）。
--
-- 开局时 match 插一行 'running'；结算消费者把它改成 'settled' —— 那条
-- `UPDATE … WHERE status = 'running'` 天然只会成功一次，就是结算的幂等闸门。
-- 'running' 而且 started_at 很久以前的行 = 丢单或卡死（对账锚点）。

CREATE TABLE battle_record (
    battle_id    TEXT PRIMARY KEY,
    status       TEXT NOT NULL CHECK (status IN ('running', 'settled')),
    -- 下标 = 席位；0 = 这个席位是 bot（bot 不在 player 表里，不发奖励）。
    player_ids   BIGINT[] NOT NULL,
    started_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    ended_at     TIMESTAMPTZ,
    winner_seat  INT,          -- -1 = 平局 / 没有赢家
    end_tick     BIGINT,
    final_hash   TEXT
);
CREATE INDEX battle_record_running ON battle_record (started_at) WHERE status = 'running';
