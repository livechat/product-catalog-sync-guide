FROM golang:1.27.3-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd/ ./cmd/
COPY internal/ ./internal/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/catalog-sync ./cmd/catalog-sync

FROM alpine:3.24
RUN apk add --no-cache ca-certificates
WORKDIR /app
COPY --from=build /out/catalog-sync /usr/local/bin/catalog-sync
RUN mkdir /app/output /app/state && chown 65532:65532 /app/output /app/state
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/catalog-sync"]
CMD ["serve"]
