# The digest names the image for all platforms. Keep the version in step with go.mod.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS source
ENV CGO_ENABLED=0 GOTOOLCHAIN=local HOME=/home/build
WORKDIR /src
RUN install -d -o 65532 -g 65532 /src /out "$HOME" /go
# The tests check file permissions, which root ignores.
USER 65532:65532
COPY go.mod go.sum ./
RUN go mod download
COPY . .

# In a stage of its own, so that no test can change what is built.
FROM source AS test
RUN go vet ./... && go test ./... && touch /out/passed

FROM source AS build
# Nothing is taken from there, but this makes the build wait for the tests.
RUN --mount=type=bind,from=test,source=/out/passed,target=/tmp/passed true
RUN scripts/third-party-licenses.sh /out/THIRD_PARTY_LICENSES.txt

ARG TARGETOS TARGETARCH
ARG VERSION=unknown COMMIT=unknown DATE=unknown
RUN GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build -trimpath \
	-ldflags "-s -w -X main.version=$VERSION -X main.commit=$COMMIT -X main.date=$DATE" \
	-o /out/passerby ./cmd/passerby
# A new volume takes over the owner and mode of the folder that it covers.
RUN install -d -m 0700 /out/root/config

FROM scratch
ARG VERSION=unknown COMMIT=unknown DATE=unknown
LABEL org.opencontainers.image.title="passerby" \
	org.opencontainers.image.description="A Jellyfin TTL user tool: temporary, view-only users that expire on their own" \
	org.opencontainers.image.source="https://github.com/anbarsaleem/passerby" \
	org.opencontainers.image.licenses="MIT" \
	org.opencontainers.image.version="$VERSION" \
	org.opencontainers.image.revision="$COMMIT" \
	org.opencontainers.image.created="$DATE"
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY LICENSE /LICENSE
COPY --from=build /out/THIRD_PARTY_LICENSES.txt /THIRD_PARTY_LICENSES.txt
COPY --from=build /out/passerby /passerby
# Only needed to use saved settings, or to set up a new server: mount a volume
# here. Nothing else is written.
COPY --from=build --chown=65532:65532 /out/root/ /
ENV PASSERBY_CONFIG_DIR=/config
USER 65532:65532
HEALTHCHECK --interval=30s --timeout=10s --start-period=30s --retries=3 CMD ["/passerby", "healthcheck"]
ENTRYPOINT ["/passerby"]
CMD ["serve"]
