// 爆爆小队 Boom Squad。
//
// 路径形式从 `boomsquad` 改成全路径，是因为 M4 开始这个 module 里**有**内部
// package 了（`core/` 和 `worms/`）。go.mod 原来那段注释预先定了这一天：
// 「真要加内部 package 时再改成全路径 —— 那时候改是一次 import 全改，
// 现在改是零收益。」
module gitlab.papegames.com/xingyin/boom-squad

go 1.25.7

require github.com/tetratelabs/wazero v1.12.0

require golang.org/x/sys v0.44.0 // indirect
