FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go dashboard.go ./
ARG TARGETOS TARGETARCH
RUN mkdir /data && chown 65532:65532 /data && chmod 700 /data && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /tunnel .

FROM scratch
COPY --from=build --chown=65532:65532 /data /data
COPY --from=build /tunnel /tunnel
USER 65532:65532
EXPOSE 2222
ENTRYPOINT ["/tunnel"]
CMD ["-config", "/config.toml", "-host-key", "/data/host_key"]
