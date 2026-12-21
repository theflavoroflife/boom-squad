-- 009：开局那刻每个席位戴着的装饰物（下标 = 席位，和 player_ids 对齐；每个席位里 id 用 : 连起来，
-- 空 = 没戴 / bot）。matchd 开局前带着每个人的会话问 `GET /v1/cosmetic/worn` 得到，经 apid 的
-- `POST /v1/battle/start?worn=` 存进来；房间里 / 对手眼里显示的是这一份 —— 之后再换的算下一局。
-- 老的行（加这一列之前开的局）是空数组，读的时候按席位数补齐。

ALTER TABLE battle_record ADD COLUMN worn TEXT[] NOT NULL DEFAULT '{}';
