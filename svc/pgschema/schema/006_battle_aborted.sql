-- 006：对局的第三种结局 —— 'aborted'（OVERVIEW §17.9 第 6 步）。
--
-- 对账发现一局开着超过一小时还停在 'running'、又没有录像（房间连同它所在的机器一起
-- 没了）：没有结果可算，就标成 'aborted'：不发金币、不动等级分（MMR 保护）。
-- 003 里那条 CHECK 是匿名的，Postgres 给它起的名字是 battle_record_status_check。

ALTER TABLE battle_record DROP CONSTRAINT battle_record_status_check;
ALTER TABLE battle_record ADD CONSTRAINT battle_record_status_check
    CHECK (status IN ('running', 'settled', 'aborted'));
