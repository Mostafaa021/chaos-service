FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /svc .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /svc /svc
EXPOSE 8080
HEALTHCHECK --interval=2s --timeout=2s --start-period=2s --retries=3 CMD ["/svc", "-healthcheck"]
ENTRYPOINT ["/svc"]
