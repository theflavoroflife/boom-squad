// 爆爆小队 Boom Squad。
//
// 路径形式从 `boomsquad` 改成全路径，是因为 M4 开始这个 module 里**有**内部
// package 了（`core/` 和 `worms/`）。go.mod 原来那段注释预先定了这一天：
// 「真要加内部 package 时再改成全路径 —— 那时候改是一次 import 全改，
// 现在改是零收益。」
module gitlab.papegames.com/xingyin/boom-squad

go 1.25.7

require (
	github.com/alicebob/miniredis/v2 v2.40.0
	github.com/jackc/pgx/v5 v5.13.0
	github.com/redis/go-redis/v9 v9.22.0
	github.com/tetratelabs/wazero v1.12.0
	google.golang.org/grpc v1.74.2
	google.golang.org/protobuf v1.36.6
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	github.com/yuin/gopher-lua v1.1.1 // indirect
	go.uber.org/atomic v1.11.0 // indirect
	golang.org/x/net v0.40.0 // indirect
	golang.org/x/sync v0.22.0 // indirect
	golang.org/x/sys v0.44.0 // indirect
	golang.org/x/text v0.41.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20250528174236-200df99c418a // indirect
)
