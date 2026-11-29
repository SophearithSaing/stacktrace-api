FROM golang:1.26-alpine AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go ./
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /server .

FROM alpine:3.23

RUN apk add --no-cache ca-certificates
WORKDIR /app
COPY --from=build /server ./server
USER 65532:65532

EXPOSE 3000
ENTRYPOINT ["./server"]
