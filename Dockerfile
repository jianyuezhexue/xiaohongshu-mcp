FROM --platform=$BUILDPLATFORM golang:1.27.5 AS builder

WORKDIR /src
# 配置 Go 模块代理为国内源
ENV GOPROXY=https://goproxy.cn,direct
ENV GOSUMDB=sum.golang.google.cn

COPY go.mod go.sum ./
RUN go mod download

COPY . .
# VERSION 由 CI 通过 --build-arg 传入，本地构建默认 dev
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w -X main.version=${VERSION}" -o /out/app .

# 复用阿里云镜像中的 Chromium、字体和运行库，应用程序由上面的源码构建。
FROM crpi-hocnvtkomt7w9v8t.cn-beijing.personal.cr.aliyuncs.com/xpzouying/xiaohongshu-mcp:v2.8.1@sha256:dadc7f089bd3a52d290e073dcfa1550f959eb15f9cf88e4278e9720a1ae3b2c8

WORKDIR /app
RUN --mount=type=bind,source=browser/browser_version_linux.txt,target=/tmp/browser_version.txt \
    VER="$(tr -d '[:space:]' < /tmp/browser_version.txt)" && \
    if [ -z "$VER" ] || [ ! -x "$XDG_CACHE_HOME/xiaohongshu-mcp/browser/$VER/chrome" ]; then \
        echo "运行镜像缺少 Chromium $VER，请更新 Dockerfile 中的镜像版本和摘要" >&2; \
        exit 1; \
    fi

COPY --from=builder /out/app /app/app
CMD ["./app"]
