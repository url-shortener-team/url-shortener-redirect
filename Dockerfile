# syntax=docker/dockerfile:1

FROM golang:1.27 AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/redirect ./cmd/redirect

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/redirect /redirect

ENV HTTP_ADDR=:8080
EXPOSE 8080
USER nonroot:nonroot

HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=3 \
    CMD ["/redirect", "healthcheck"]

ENTRYPOINT ["/redirect"]
