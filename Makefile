# 统一构建入口（13 章）。
#
# 三个目标职责不同，不要混用：
#   make build-local  前端构建 + 只编本机平台一个二进制（日常开发与验收用）
#   make build        前端构建 + 六平台交叉编译 + 打包发布压缩档（仅发布时用，11.2.2 / 11.2.3）
#   make dev          前端 dev server（Go 侧在 M2.0 之前不参与）
#
# 构建顺序不可颠倒：//go:embed all:web/dist 在编译期读目录，缺 web/dist 则 go build
# 直接失败（11.1 / 11.2.1）。因此每个编译目标都必须先做 13.1.4 的 web/dist 兜底两步。

WEB_DIR  := web
DIST_DIR := $(WEB_DIR)/dist
BIN      := notes-server
DIST_SRC := scripts/dist

ifeq ($(OS),Windows_NT)
	EXE := .exe
else
	EXE :=
endif

# 六平台目标矩阵（11.2.2）：GOOS/GOARCH -> 压缩包名与二进制名
PLATFORMS := windows/amd64 windows/arm64 linux/amd64 linux/arm64 darwin/arm64 darwin/amd64

.PHONY: all build build-local dev dist-fallback clean test

all: build-local

# ---- 13.1.4 web/dist 兜底两步：建目录 + 缺失时写占位 index.html ----
# 仓库里零 dist 内容、零 dirty；不要改用 .gitignore 的 negated pattern 提交占位文件。
dist-fallback:
	@mkdir -p $(DIST_DIR)
	@if [ ! -f $(DIST_DIR)/index.html ]; then \
		printf '<!doctype html>\n<title>notes</title>\n<p>web/dist 占位：请先在 web/ 下执行 npm run build</p>\n' > $(DIST_DIR)/index.html; \
	fi

# ---- 只编本机平台（日常开发与验收用；产物名见 11.2.3 / 15.3） ----
build-local: dist-fallback
	cd $(WEB_DIR) && npm run build
	CGO_ENABLED=0 go build -ldflags="-s -w" -o $(BIN)$(EXE) ./cmd/server

# ---- 六平台交叉编译 + 打包发布压缩档（仅发布时用，11.2.2 / 11.2.3） ----
# 每个平台：建临时目录 -> 拷贝二进制 + 4 个随包文件 -> zip -> 清理临时目录
build: dist-fallback
	cd $(WEB_DIR) && npm run build
	@rm -rf dist
	@mkdir -p dist
	@for t in $(PLATFORMS); do \
		GOOS=$${t%/*}; GOARCH=$${t#*/}; \
		bin="$(BIN)-$$GOOS-$$GOARCH"; \
		if [ "$$GOOS" = "windows" ]; then bin="$$bin.exe"; fi; \
		echo "building $$bin"; \
		GOOS=$$GOOS GOARCH=$$GOARCH CGO_ENABLED=0 \
			go build -ldflags="-s -w" -o "dist/$$bin" ./cmd/server || exit 1; \
		echo "packing dist/$(BIN)-$$GOOS-$$GOARCH.zip"; \
		rm -rf "dist/.pkgtmp" && mkdir -p "dist/.pkgtmp"; \
		cp "dist/$$bin" "dist/.pkgtmp/$$bin"; \
		cp "$(DIST_SRC)/start.bat" "dist/.pkgtmp/start.bat"; \
		cp "$(DIST_SRC)/start.sh" "dist/.pkgtmp/start.sh"; \
		cp "$(DIST_SRC)/README.txt" "dist/.pkgtmp/README.txt"; \
		cp "notes-server.env.example" "dist/.pkgtmp/notes-server.env.example"; \
		cd dist/.pkgtmp && zip -q -r "../$(BIN)-$$GOOS-$$GOARCH.zip" "$$bin" "notes-server.env.example" start.bat start.sh README.txt && cd ../..; \
		rm -rf "dist/.pkgtmp"; \
	done

# ---- 前端 dev server（M3.1 起配合后端联调） ----
dev: dist-fallback
	cd $(WEB_DIR) && npm run dev

# ---- 单元测试与组件测试（15.3：每次提交都应跑） ----
test:
	go test ./...
	cd $(WEB_DIR) && npm test

clean:
	rm -rf dist $(BIN) $(BIN).exe
	rm -rf $(DIST_DIR)
