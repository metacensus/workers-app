# syntax=docker/dockerfile:1

# Build natively and cross-compile: no QEMU per target architecture.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS build
WORKDIR /src
ARG TARGETOS TARGETARCH VERSION
RUN test -n "$VERSION" || (echo "build with --build-arg VERSION=<release>" && exit 1)
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-X github.com/metacensus/workers-app/lib/workers.Version=${VERSION}" -o /bin/seed-worker ./cmd/workers/seed

# The datasets are embedded in the binary, so one image pins code and data.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /bin/seed-worker /bin/seed-worker
EXPOSE 8081
ENTRYPOINT ["/bin/seed-worker"]
