#!/usr/bin/env bash
# 重新生成 hosts/internal/battlepb（gRPC 的 Go 代码）。
#
# 要 protoc（>= 3.21）和两个 Go 插件：
#   go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.6
#   go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.5.1
# 生成结果提交进仓库，所以 CI 不需要 protoc、不跑这个脚本；改了 proto 才跑。
#
# 用法：scripts/gen-proto.sh          （protoc 和插件在 PATH 里）
#       PATH="$PWD/target/hv/bin:$PATH" scripts/gen-proto.sh   （本机把 protoc 解压在 target/hv/protoc 时）
set -euo pipefail
cd "$(dirname "$0")/.."
protoc --go_out=. --go_opt=module=gitlab.papegames.com/xingyin/boom-squad \
  --go-grpc_out=. --go-grpc_opt=module=gitlab.papegames.com/xingyin/boom-squad \
  -I proto proto/battle/v1/battle.proto
echo "generated hosts/internal/battlepb"
