-- 008：装饰物"戴着"的一览（换装饰物）。和 owned 一样是一个 bitset 列（bit 下标 = content/cosmetics.txt
-- 的行号）；每种（id 的前缀：hat / grave / skin）最多一位是 1，由 econ.WearCosmetic 守。
-- 买了只是拥有，戴上是在说"我用这件"—— 两件事分开，所以两列（局里怎么把戴着的显示出来是后面的事）。

ALTER TABLE player_cosmetic ADD COLUMN worn BYTEA NOT NULL DEFAULT ''::bytea;
