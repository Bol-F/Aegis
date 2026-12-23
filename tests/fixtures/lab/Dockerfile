# syntax=docker/dockerfile:1
# Synthetic lab services. Never part of a production image.
# Build from the repository root:
#   docker build -f tests/fixtures/lab/Dockerfile -t aegis-lab .
FROM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY tests/fixtures ./tests/fixtures
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -mod=readonly -trimpath -ldflags="-s -w" -o /out/lab ./tests/fixtures/lab \
    && mkdir /out/material

FROM scratch
COPY --from=build /out/lab /lab
# A named volume mounted here inherits the owner, so "certs" can write to it.
COPY --from=build --chown=65532:65532 --chmod=0700 /out/material /material
USER 65532:65532
ENTRYPOINT ["/lab"]
