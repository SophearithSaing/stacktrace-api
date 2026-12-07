FROM golang:1.26-alpine AS build

RUN CGO_ENABLED=0 GOBIN=/out go install \
    -tags='no_clickhouse,no_libsql,no_mssql,no_mysql,no_sqlite3,no_vertica,no_ydb' \
    github.com/pressly/goose/v3/cmd/goose@v3.30.2

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go ./
COPY internal ./internal
COPY migrations ./migrations
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /server .

FROM alpine:3.23

RUN apk add --no-cache ca-certificates
WORKDIR /app
COPY --from=build /server ./server
COPY --from=build /out/goose /usr/local/bin/goose
COPY migrations/*.sql ./migrations/
USER 65532:65532

EXPOSE 3000
ENTRYPOINT ["./server"]
