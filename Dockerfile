# chaosctl image — used by the Jenkins stage (design §17), `chaosctl serve` and `chaosctl agent` (examples/server).
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath \
      -ldflags="-s -w -X github.com/Mostafaa021/chaos-service/internal/cli.Version=${VERSION}" \
      -o /chaosctl ./cmd/chaosctl

# Not distroless: Jenkins runs this image as an agent container, which needs a
# shell for `sh` steps and `sleep` to keep the pod alive (examples/jenkins).
FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -u 65532 -h /work chaos
COPY --from=build /chaosctl /usr/local/bin/chaosctl
# Extra traffic (design §15): the agent starts k6 as a child process.
COPY --from=grafana/k6:2.4.0 /usr/bin/k6 /usr/local/bin/k6
USER 65532:65532
WORKDIR /work
ENTRYPOINT ["chaosctl"]
