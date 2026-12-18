# syntax=docker/dockerfile:1

# Go cross-compiles on the builder's own platform, so the multi-arch image needs no emulation.
FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /acquired-taste ./cmd/acquired-taste

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /acquired-taste /acquired-taste
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/acquired-taste"]
