FROM golang:1.27-alpine AS build

WORKDIR /src

COPY go.mod /src/
COPY go.sum /src/

ENV GOPROXY=https://goproxy.cn,direct

RUN go mod download

COPY ./serve /src/serve
COPY ./common /src/common

RUN go build -o /out/talkmesh ./serve/main


FROM alpine:3.22

ENV TZ=Asia/Shanghai
RUN sed -i 's#dl-cdn.alpinelinux.org#mirrors.aliyun.com#g' /etc/apk/repositories \
    && apk add --no-cache tzdata

WORKDIR /app

COPY --from=build /out/talkmesh /app/talkmesh

EXPOSE 8899 8900

CMD ["/app/talkmesh"]
