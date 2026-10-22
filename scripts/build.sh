#!/bin/sh
# 无 make 环境时的等价构建入口（13 章 / 15.3.3）。
#
# 用法：
#   sh scripts/build.sh            # 等价于 make build-local（只编本机平台）
#   sh scripts/build.sh all        # 等价于 make build（六平台交叉编译 + 打包，仅发布用）
#
# 与 Makefile 一样，编译前必须先做 13.1.4 的 web/dist 兜底两步，
# 否则 //go:embed all:web/dist 会让 go build 直接失败（11.1）。
set -e

BIN="notes-server"
DIST_SRC="scripts/dist"
EXE=""
case "$(uname -s)" in
  MINGW*|MSYS*|CYGWIN*) EXE=".exe" ;;
esac

# ---- 13.1.4 web/dist 兜底两步 ----
mkdir -p web/dist
if [ ! -f web/dist/index.html ]; then
  printf '<!doctype html>\n<title>notes</title>\n<p>web/dist placeholder: run npm run build under web/</p>\n' > web/dist/index.html
fi

# ---- 前端必须先构建（11.2.1） ----
cd web && npm run build && cd ..

if [ "$1" = "all" ]; then
  rm -rf dist
  mkdir -p dist
  for t in windows/amd64 windows/arm64 linux/amd64 linux/arm64 darwin/arm64 darwin/amd64; do
    GOOS=${t%/*}; GOARCH=${t#*/}
    bin="$BIN-$GOOS-$GOARCH"
    # Go 的 -o 不会自动补 .exe；不加则 Windows 产物无法双击运行（11.2.2）
    [ "$GOOS" = "windows" ] && bin="${bin}.exe"
    echo "building $bin"
    # 必须用「命令前缀」形式：单独成行的赋值不会传给子进程，
    # CI 上会产出六个相同的本机平台二进制（11.4.1）
    GOOS=$GOOS GOARCH=$GOARCH CGO_ENABLED=0 \
      go build -ldflags="-s -w" -o "dist/$bin" ./cmd/server

    # ---- 11.2.3 打包：每个平台一个 zip（11.2.2 命名） ----
    echo "packing dist/$BIN-$GOOS-$GOARCH.zip"
    rm -rf dist/.pkgtmp && mkdir -p dist/.pkgtmp
    cp "dist/$bin" "dist/.pkgtmp/$bin"
    cp "$DIST_SRC/start.bat" "dist/.pkgtmp/start.bat"
    cp "$DIST_SRC/start.sh" "dist/.pkgtmp/start.sh"
    cp "$DIST_SRC/README.txt" "dist/.pkgtmp/README.txt"
    cp "notes-server.env.example" "dist/.pkgtmp/notes-server.env.example"
    ( cd dist/.pkgtmp && zip -q -r "../$BIN-$GOOS-$GOARCH.zip" "$bin" notes-server.env.example start.bat start.sh README.txt )
    rm -rf dist/.pkgtmp
  done
else
  CGO_ENABLED=0 go build -ldflags="-s -w" -o "$BIN$EXE" ./cmd/server
fi
