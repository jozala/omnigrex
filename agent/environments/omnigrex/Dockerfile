# Releases supply an exact published golden digest. The local mise task builds
# this development-only tag from the same checkout and target platform first.
ARG OMNIGREX_GOLDEN_IMAGE=omnigrex/development-golden:dev
ARG OMNIGREX_DEVELOPMENT_IMAGE=development
FROM --platform=$BUILDPLATFORM golang:1.27.0-bookworm@sha256:ded31c68586d2e49e760acc2e65a884b23d032e9bbbed0ae0c55abd3fcaf4452 AS downloads
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
# Download all versions in the project graph, including lazy-loaded dependencies.
RUN go mod download all
COPY scripts/deadcode.sh ./
# Include the Go-based development tools' module graphs, without retaining binaries.
RUN deadcode_version="$(sed -n "s/^deadcode_version='\(.*\)'/\1/p" deadcode.sh)" && \
    test -n "$deadcode_version" && go install "golang.org/x/tools/cmd/deadcode@$deadcode_version"
COPY agent/environments/omnigrex/deb-packages.sha256 /tmp/deb-packages.sha256
RUN test "$TARGETARCH" = amd64 && mkdir /debs && \
    while read -r checksum asset; do \
      case "$checksum" in ''|'#'*) continue ;; esac; \
      file="/debs/${asset##*/}"; \
      curl --fail --silent --show-error --location "https://deb.debian.org/debian/$asset" -o "$file" && \
      echo "$checksum  $file" | sha256sum -c - || exit 1; \
    done < /tmp/deb-packages.sha256
COPY agent/environments/omnigrex/tool-downloads.sha256 /tmp/tool-downloads.sha256
RUN mkdir /tools && \
    while read -r checksum url; do \
      case "$checksum" in ''|'#'*) continue ;; esac; \
      file="/tools/${url##*/}"; \
      curl --fail --silent --show-error --location "$url" -o "$file" && \
      echo "$checksum  $file" | sha256sum -c - || exit 1; \
    done < /tmp/tool-downloads.sha256 && \
    tar -xzf /tools/docker-29.8.1.tgz -C /tools && \
    chmod 0755 /tools/docker-compose-linux-x86_64 /tools/buildx-v0.38.0.linux-amd64

# Target-platform distributions, separate from the build-host module downloader.
# qualification-go also supplies the lightweight documentation-context check.
FROM golang:1.27.0-bookworm@sha256:ded31c68586d2e49e760acc2e65a884b23d032e9bbbed0ae0c55abd3fcaf4452 AS qualification-go
FROM node:24.22.2-bookworm@sha256:8fa96264f302f58bbb13aa7339c541547b56975766ce956c875da149452a3e40 AS repository-node
# The image adds these to the Node distribution. nodejs would run Pi's Node, and yarn is not in /usr/local.
RUN cd /usr/local/bin && rm nodejs yarn yarnpkg docker-entrypoint.sh

FROM ${OMNIGREX_GOLDEN_IMAGE} AS development
ARG VERSION=dev
LABEL org.opencontainers.image.source="https://github.com/jozala/omnigrex" \
      org.opencontainers.image.revision="${VERSION}"
USER 0:0
ARG TARGETARCH
RUN --network=none --mount=type=bind,from=downloads,source=/debs,target=/tmp/debs,readonly \
    test "$TARGETARCH" = amd64 && \
    test "$(dpkg --print-architecture)" = amd64 && \
    test -d /home/omnigrex/.local/share/mise && \
    test -d /home/omnigrex/.local/share/omnigrex-tool-data && \
    . /etc/os-release && test "$ID:$VERSION_ID" = debian:12 && \
    dpkg --install /tmp/debs/*.deb && \
    update-alternatives --set iptables /usr/sbin/iptables-legacy && \
    update-alternatives --set ip6tables /usr/sbin/ip6tables-legacy
COPY --from=downloads /tools/docker/ /usr/local/bin/
COPY --from=downloads /tools/docker-compose-linux-x86_64 /usr/local/lib/docker/cli-plugins/docker-compose
COPY --from=downloads /tools/buildx-v0.38.0.linux-amd64 /usr/local/lib/docker/cli-plugins/docker-buildx
COPY --from=downloads /go/pkg/mod/cache/download/ /opt/omnigrex/go-proxy/
# Immutable shared installations are outside every runtime attachment. Mise
# selects them only when the working revision requests these versions.
COPY --chown=0:0 --chmod=0555 --from=qualification-go /usr/local/go/ /usr/local/share/mise/installs/go/1.27.0/
COPY --chown=0:0 --chmod=0555 --from=repository-node /usr/local/ /usr/local/share/mise/installs/node/24.22.2/
# Mise also repairs native major/minor/latest aliases during install. Initialize
# them as root at build time so non-root, read-only matching Turns need no writes.
COPY mise.toml /tmp/image-tools/mise.toml
COPY scripts/development-environment.sh /tmp/image-tools/scripts/development-environment.sh
RUN --network=none HOME=/tmp/image-tools/home MISE_DATA_DIR=/tmp/image-tools/data \
    MISE_CACHE_DIR=/tmp/image-tools/cache MISE_STATE_DIR=/tmp/image-tools/state \
    MISE_TRUSTED_CONFIG_PATHS=/tmp/image-tools mise -C /tmp/image-tools install --yes && \
    rm -rf /tmp/image-tools
RUN chmod -R a-w /opt/omnigrex/go-proxy && \
    test "$(docker --version | cut -d ' ' -f 3)" = '29.8.1,' && \
    docker compose version && docker buildx version && \
    test "$(jq --version)" = jq-1.6 && gcc --version && make --version
USER 10001:10001
WORKDIR /workspace

# Disposable browser fixture: install only npm packages and the pinned browser,
# never install-deps. A missing system library must fail qualification.
FROM ${OMNIGREX_DEVELOPMENT_IMAGE} AS browser-qualification
USER 0:0
RUN mkdir -p /opt/qualification/browser && chown 10001:10001 /opt/qualification/browser
WORKDIR /opt/qualification/browser
COPY --chown=10001:10001 ui/package.json ui/package-lock.json ui/.npmrc ./
COPY --chown=10001:10001 ui/scripts/check-chromium.mjs ./check-chromium.mjs
COPY --chown=10001:10001 mise.toml ./mise.toml
COPY --chown=10001:10001 scripts/development-environment.sh ./scripts/development-environment.sh
USER 10001:10001
ENV HOME=/home/omnigrex PLAYWRIGHT_BROWSERS_PATH=0
RUN mise trust && mise exec -- npm ci --no-audit --no-fund && mise exec -- npx playwright install --only-shell chromium
ENTRYPOINT ["mise", "exec", "--", "node", "check-chromium.mjs"]

# Disposable cache tests use the published image toolchains, never injected replacements.
FROM downloads AS cache-test-build
COPY agent/environments/omnigrex/*_test.go ./agent/environments/omnigrex/
RUN GOOS=linux GOARCH=$TARGETARCH go test -c -o /out/cache.test ./agent/environments/omnigrex

FROM ${OMNIGREX_DEVELOPMENT_IMAGE} AS cache-qualification
COPY --from=cache-test-build /out/cache.test /opt/qualification/cache.test
COPY go.mod go.sum /opt/qualification/module/
COPY agent/pi/selected-bundle.json /opt/qualification/selected-bundle.json
COPY scripts/development-environment.sh /opt/qualification/development-environment.sh
COPY scripts/go-test.sh /opt/qualification/go-test.sh
ENTRYPOINT ["/opt/qualification/cache.test", "-test.v"]

# Catch repository test-tool dependencies before publishing a candidate image.
FROM cache-qualification AS repository-qualification
COPY . /workspace
COPY --from=development-docs / /workspace/docs/
COPY --from=development-workflows / /workspace/.github/
COPY --from=development-website /Dockerfile /workspace/website/Dockerfile
COPY --from=development-website /scripts/build.sh /scripts/changes.mjs /workspace/website/scripts/
ENV PATH=/usr/local/bin:/usr/bin:/bin \
    MISE_TRUSTED_CONFIG_PATHS=/workspace HOME=/tmp GOPATH=/var/tmp/go-modules GOCACHE=/var/tmp/go-build \
    GOPROXY=file:///opt/omnigrex/go-proxy,https://proxy.golang.org,direct \
    GOFLAGS="-p=2 -modcacherw" GOMAXPROCS=4
ENTRYPOINT ["mise", "exec", "--", "/bin/sh", "scripts/go-test.sh", "-race", "./...", "./.github/workflows"]
