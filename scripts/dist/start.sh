#!/bin/sh
# 动态发现带平台后缀的二进制（11.2.3：glob 至少两个 '-'，排除 .env.example 与 .exe）
cd "$(dirname "$0")"
BIN=$(ls notes-server-*-* 2>/dev/null | grep -v '\.exe$' | head -1)
if [ -z "$BIN" ]; then
  echo "未找到 notes-server 可执行文件"
  exit 1
fi
DATA_DIR=./data COOKIE_SECURE=false exec "./$BIN"
