-- 004：装饰性解锁（OVERVIEW §20.6）。一个玩家一行，一个 bitset 列。
--
-- bit 下标 = content/cosmetics.txt 里的行号（不算注释）。那张表永久 append-only，
-- 由 CI 守（scripts/append-only.sh）—— 否则一次重排会让玩家的皮肤变成别人的。
-- 1000 个装饰物 = 125 字节，一次读、一个列，开局拷 Display 时不用 N 行 join。

CREATE TABLE player_cosmetic (
    player_id  BIGINT PRIMARY KEY REFERENCES player,
    owned      BYTEA  NOT NULL DEFAULT ''::bytea,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
