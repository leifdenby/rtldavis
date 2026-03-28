# syntax=docker/dockerfile:1

############################
# Builder (Go Modules mode)
############################
FROM golang:1.24 AS builder

ARG GIT_SHA=unknown

RUN apt-get update && apt-get install -y --no-install-recommends \
    git cmake pkg-config build-essential \
    libusb-1.0-0-dev librtlsdr-dev \
 && rm -rf /var/lib/apt/lists/*

# Enable Go Modules mode (default in Go 1.11+)
WORKDIR /app

# Copy go.mod and go.sum first to leverage Docker layer caching
COPY go.mod go.sum ./
RUN go mod download

# Copy the rest of the source code
COPY ./ ./

# Build the binaries without debugging symbols
RUN CGO_ENABLED=1 go build -o /tmp/rtldavis .
RUN CGO_ENABLED=1 go build -o /tmp/freqscan ./cmd/freqscan
RUN CGO_ENABLED=1 go build -o /tmp/freqcal ./cmd/freqcal
RUN CGO_ENABLED=1 go build -o /tmp/freqscope ./cmd/freqscope
RUN CGO_ENABLED=1 go build -o /tmp/paramsweep ./cmd/paramsweep

############################
# Runtime
############################
FROM debian:bookworm-slim AS runtime

ARG GIT_SHA=unknown
LABEL org.opencontainers.image.revision=$GIT_SHA

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    libusb-1.0-0 librtlsdr0 rtl-sdr \
 && rm -rf /var/lib/apt/lists/*

# Copy the built binaries from the builder stage
COPY --from=builder /tmp/rtldavis /usr/local/bin/rtldavis
COPY --from=builder /tmp/freqscan /usr/local/bin/freqscan
COPY --from=builder /tmp/freqcal /usr/local/bin/freqcal
COPY --from=builder /tmp/freqscope /usr/local/bin/freqscope
COPY --from=builder /tmp/paramsweep /usr/local/bin/paramsweep

# Default command runs rtldavis; override or use docker exec for tools like rtl_test
ENTRYPOINT ["/usr/local/bin/rtldavis"]
CMD ["-tf","EU","-tr","1"]
