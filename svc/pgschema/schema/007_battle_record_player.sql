-- 007：战绩接口按玩家找对局（`GET /v1/matches`）：`player_ids @> ARRAY[pid]` 走 GIN 索引。
-- 没有它是一次全表扫 —— 现在表很小，但这个接口是玩家每打开一次个人页就查一次。

CREATE INDEX IF NOT EXISTS battle_record_player ON battle_record USING GIN (player_ids);
