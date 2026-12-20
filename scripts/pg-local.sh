#!/usr/bin/env bash
#
# pg-local.sh —— 在本机跑要 PostgreSQL 的那些测试（账号存储、经济、结算、对账）。
#
#   scripts/pg-local.sh                  起一个便携版的 PostgreSQL 17，跑 go test -count=1 ./...，跑完关掉
#   scripts/pg-local.sh ./svc/econ/ …    只跑这些包
#   scripts/pg-local.sh up               只把库起着不关，打印连接串（手工看库、给别的脚本用）
#   scripts/pg-local.sh down             关掉
#   scripts/pg-local.sh psql             用 psql 连上这个库
#   scripts/pg-local.sh gates            用这个库跑 scripts/roomd-gates.sh（第 32–37 条的账号走 PG）
#   scripts/pg-local.sh pairs            用这个库跑 scripts/econ-pairs.sh（§20.10 的配对验证：拆掉机制，测试必须红）
#
# 第一次跑会下载 EDB 的二进制包（约 330 MB，只解出 bin / lib / share）到 target/pg/、
# initdb 一次（target/pg-data/）；之后一秒内起来。库只听 127.0.0.1:5499（PG_LOCAL_PORT
# 可改），本机 trust 认证，数据在 target/pg-data/。每次 test / gates 都先把库清成一张白纸
# （CI 每次作业也是新的容器）；`up` 起着的库不动，手工放进去的东西留到下次 test。
#
# **这是开发工具，不是部署方式**：CI 用的是 postgres:17 的容器。两边同一个大版本，
# 同一份迁移（svc/pgschema）各跑一遍。测试和 CI 用同一组环境变量：PG_TEST_URL
# （pgschema.TestURL 读它）、PG_REQUIRED=1（连不上是失败，不是跳过）、GATED_DB
# （闸表第 32–37 条里带 -db 的 gated 用它）。

set -u
cd "$(dirname "$0")/.." || exit 2

VERSION=17.10-1
PORT=${PG_LOCAL_PORT:-5499}
PGBIN=target/pg/pgsql/bin
DATA=target/pg-data
LOG=target/pg.log
URL="postgres://postgres@127.0.0.1:$PORT/postgres?sslmode=disable"

case "$(uname -s)" in
MINGW* | MSYS*) EXE=.exe ;;
*)
	echo "pg-local.sh: only the Windows dev machine is wired up; elsewhere install PostgreSQL 17 and set PG_TEST_URL" >&2
	exit 2
	;;
esac

running() { "$PGBIN/pg_ctl$EXE" -D "$DATA" status >/dev/null 2>&1; }

# install 下载、解压、initdb —— 每一样都只在第一次。
install() {
	if [ ! -x "$PGBIN/pg_ctl$EXE" ]; then
		echo "pg-local: downloading PostgreSQL $VERSION (about 330 MB, once)"
		mkdir -p target/pg
		curl -sS -L --retry 3 -o target/pg/pg.zip \
			"https://get.enterprisedb.com/postgresql/postgresql-$VERSION-windows-x64-binaries.zip" || exit 2
		# Git Bash 自带的 unzip 里 `*` 不跨目录（只会解出 share/ 的第一层，initdb 随后找不到
		# 时区表）；Windows 自带的 tar（bsdtar）跨。
		"$SYSTEMROOT/System32/tar.exe" -xf target/pg/pg.zip -C target/pg \
			--include "pgsql/bin/*" "pgsql/lib/*" "pgsql/share/*" || exit 2
		rm -f target/pg/pg.zip
	fi
	if [ ! -f "$DATA/PG_VERSION" ]; then
		echo "pg-local: initdb (once)"
		"$PGBIN/initdb$EXE" -D "$DATA" -U postgres -A trust -E UTF8 --locale=C >/dev/null || exit 2
	fi
}

start() {
	install
	if ! running; then
		"$PGBIN/pg_ctl$EXE" -D "$DATA" -l "$LOG" -w -t 30 \
			-o "-p $PORT -c listen_addresses=127.0.0.1" start >/dev/null ||
			{ echo "pg-local: PostgreSQL did not start (see $LOG)" >&2; exit 2; }
	fi
}

stop() {
	if running; then
		"$PGBIN/pg_ctl$EXE" -D "$DATA" stop -m fast -w >/dev/null
	fi
}

# fresh 把库清成一张白纸：CI 每次作业都是新的容器，这里 test / gates 也每次从空库开始 ——
# 上一次失败留下的行（比如回拨过时间、还在 'running' 的对局）不会让下一次莫名其妙地红。
fresh() {
	"$PGBIN/psql$EXE" -q "$URL" -c "DROP SCHEMA public CASCADE; CREATE SCHEMA public;" >/dev/null 2>&1 ||
		{ echo "pg-local: could not reset the database" >&2; exit 2; }
}

MODE=${1:-test}
case "$MODE" in
up | down | psql | gates | pairs) shift ;;
*) MODE=test ;; # 没有参数，或者第一个参数就是包名
esac

# own 把库起好：别人用 `up` 起着的库不动；这里起着的，跑完（或者 Ctrl-C、出错）就关掉。
own() {
	ALREADY_UP=0
	running && ALREADY_UP=1
	start
	[ "$ALREADY_UP" = 1 ] || trap stop EXIT
}

case "$MODE" in
up)
	start
	echo "PG_TEST_URL=$URL"
	echo "GATED_DB=$URL"
	;;
down)
	stop
	;;
psql)
	start
	exec "$PGBIN/psql$EXE" "$URL" "$@"
	;;
gates)
	own
	fresh
	GATED_DB=$URL PG_TEST_URL=$URL PG_REQUIRED=1 bash scripts/roomd-gates.sh
	;;
pairs)
	own
	fresh
	PSQL=$PGBIN/psql$EXE PG_TEST_URL=$URL PG_REQUIRED=1 bash scripts/econ-pairs.sh "$@"
	;;
test)
	own
	fresh
	[ $# -gt 0 ] || set -- ./...
	echo "pg-local: PostgreSQL $VERSION on 127.0.0.1:$PORT"
	PG_TEST_URL=$URL GATED_DB=$URL PG_REQUIRED=1 go test -count=1 "$@"
	;;
esac
