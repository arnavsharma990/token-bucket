# Multi-stage build: compile static binaries, ship on a minimal base.
FROM golang:1.23-alpine AS build

WORKDIR /src
COPY go.mod ./
RUN go mod download

COPY . .

ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath \
        -ldflags "-s -w -X main.version=${VERSION}" \
        -o /out/ratelimitd ./cmd/ratelimitd && \
    CGO_ENABLED=0 go build -trimpath \
        -ldflags "-s -w -X main.version=${VERSION}" \
        -o /out/tbctl ./cmd/tbctl

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /out/ratelimitd /ratelimitd
COPY --from=build /out/tbctl /tbctl

EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/ratelimitd"]
