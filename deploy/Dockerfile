# syntax=docker/dockerfile:1
# Build from the repository root: docker build -f deploy/Dockerfile .
FROM node:24-alpine@sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f AS web
WORKDIR /src/web
RUN npm install --global pnpm@12.26.0
COPY web/package.json web/pnpm-lock.yaml ./
RUN --mount=type=cache,target=/pnpm-store pnpm install --frozen-lockfile --store-dir /pnpm-store
COPY web ./
RUN pnpm run build

FROM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd/aegis ./cmd/aegis
COPY internal ./internal
COPY migrations ./migrations
COPY --from=web /src/cmd/aegis/assets/dist ./cmd/aegis/assets/dist
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -mod=readonly -trimpath -ldflags="-s -w" -o /out/aegis ./cmd/aegis \
    && mkdir /out/state
# The licences of every module that is compiled in. A module without one fails.
RUN --mount=type=cache,target=/go/pkg/mod mkdir -p /out/licenses/go && cp /usr/local/go/LICENSE /out/licenses/go/ \
    && go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}' ./cmd/aegis > /tmp/modules \
    && sort -u /tmp/modules | while read -r path dir; do \
        mkdir -p "/out/licenses/$path" && cp "$dir"/LICENSE* "/out/licenses/$path/" || exit 1; \
        find "$dir" -maxdepth 1 -name 'NOTICE*' -exec cp {} "/out/licenses/$path/" ';'; \
    done

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /out/aegis /aegis
COPY --from=build /out/licenses /licenses
# The verifier keeps its position here. A named volume inherits the owner.
COPY --from=build --chown=65532:65532 --chmod=0700 /out/state /state
USER 65532:65532
ENTRYPOINT ["/aegis"]
