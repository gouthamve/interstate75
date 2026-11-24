# Cross-compiler for the board firmware. Nothing here is needed on the host.
FROM ubuntu:24.04

ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
        build-essential cmake ninja-build git ca-certificates pkg-config python3 \
        gcc-arm-none-eabi libnewlib-arm-none-eabi libstdc++-arm-none-eabi-newlib \
        libusb-1.0-0-dev \
    && rm -rf /var/lib/apt/lists/*

# The repository is bind-mounted from the host with a different owner.
RUN git config --system --add safe.directory '*'

WORKDIR /work
