# syntax=docker/dockerfile:1

# Build natively and cross-compile: no QEMU per target architecture.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
ARG TARGETOS TARGETARCH VERSION
RUN test -n "$VERSION" || (echo "build with --build-arg VERSION=<release>" && exit 1)
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-X github.com/metacensus/workers-app/lib/workers.Version=${VERSION}" -o /bin/seed-worker ./cmd/workers/seed

# The datasets are embedded in the binary, so one image pins code and data.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /bin/seed-worker /bin/seed-worker
EXPOSE 8081
ENTRYPOINT ["/bin/seed-worker"]
