# syntax=docker/dockerfile:1.7
FROM golang:1.27-alpine AS build
ARG GOPROXY=https://goproxy.cn,direct
ENV GOPROXY=${GOPROXY} GOSUMDB=sum.golang.google.cn
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/web ./cmd/workorder-web \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/bot ./cmd/workorder-bot

# Alpine 运行时：非 root、无 shell 暴露；CA 证书从构建阶段复制
FROM alpine:3.20
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/web /web
COPY --from=build /out/bot /bot
USER 65532:65532
EXPOSE 8080
# 多二进制镜像：用 CMD 默认 web，compose 的 command 覆盖为 /bot
CMD ["/web"]
