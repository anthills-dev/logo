FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/logoproxy ./cmd/logoproxy

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=build /out/logoproxy /app/logoproxy
ENV DATA_DIR=/app/run_tree \
    ADDR=0.0.0.0:8080
VOLUME /app/run_tree
EXPOSE 8080
ENTRYPOINT ["/app/logoproxy"]
