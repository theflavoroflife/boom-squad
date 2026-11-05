// 爆爆小队 Boom Squad。
//
// 没写成 `gitlab.papegames.com/<ns>/boom-squad` 那种全路径形式：namespace
// 还没定，而这个 module 里没有任何内部 import（`hosts/` 下两个都是独立
// main，只用 wazero），所以路径形式现在是纯装饰。真要加内部 package
// 时再改成全路径 —— 那时候改是一次 import 全改，现在改是零收益。
module boomsquad

go 1.25.7

require github.com/tetratelabs/wazero v1.12.0

require golang.org/x/sys v0.44.0 // indirect
