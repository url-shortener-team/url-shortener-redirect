# syntax=docker/dockerfile:1

FROM golang:1.27 AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

# Set by the release workflow; local builds report "dev".
ARG VERSION=dev
ARG REVISION=unknown

COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags="-s -w -X main.version=${VERSION} -X main.revision=${REVISION}" \
    -o /out/redirect ./cmd/redirect

FROM gcr.io/distroless/static-debian12:nonroot
ARG VERSION=dev
ARG REVISION=unknown
LABEL org.opencontainers.image.title="url-shortener-redirect" \
      org.opencontainers.image.description="Redirect Service of URL Shortener" \
      org.opencontainers.image.source="https://github.com/url-shortener-team/url-shortener-redirect" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${REVISION}"
COPY --from=build /out/redirect /redirect

ENV HTTP_ADDR=:8080
EXPOSE 8080
USER nonroot:nonroot

HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=3 \
    CMD ["/redirect", "healthcheck"]

ENTRYPOINT ["/redirect"]
