.PHONY: setup server build test start stop restart status logs

# Tools for talking to a board over USB (mpremote is only used to put a
# board that still runs MicroPython into its bootloader).
setup:
	python3 -m venv .venv
	.venv/bin/pip install -q mpremote

# Run the display server here: control page on :8075, boards connect to :7575.
# Boards are kept on the firmware in firmware/build, if it has been built.
server:
	go run ./server/cmd/i75d -firmware firmware/build/i75.bin

# Or run it in the background on a Mac (a launchd agent, so it also starts
# at login until stopped): start, stop, restart (after changing the code),
# status, and logs to follow data/i75d.log.
start stop restart status logs:
	@tools/service.sh $@

# Build the server binary, e.g. `make build GOOS=linux GOARCH=arm64` for a Pi.
build:
	GOOS=$(GOOS) GOARCH=$(GOARCH) go build -o i75d ./server/cmd/i75d

test:
	go test ./...

# --- Board firmware (firmware/) ---

FW_BUILD = firmware/build
FW_SOURCES = $(wildcard firmware/src/*) firmware/CMakeLists.txt firmware/partitions.json
# Boards report this; the server updates any that report something else.
FW_VERSION = $(shell cat $(FW_SOURCES) | shasum -a 256 | cut -c1-12)
FW_DOCKER = docker run --rm -v "$(CURDIR)":/work -w /work i75-build
PYTHON = .venv/bin/python

.PHONY: firmware firmware-image firmware-test flash config show monitor

firmware-image:
	docker build -q -t i75-build firmware/docker

# Build the firmware in Docker: $(FW_BUILD)/i75.uf2 for USB, i75.bin for the
# server to send to boards over WiFi.
firmware: firmware-image
	git submodule update --init --depth 1 third_party/pico-sdk
	git -C third_party/pico-sdk submodule update --init --depth 1 lib/cyw43-driver lib/lwip lib/tinyusb lib/mbedtls
	$(FW_DOCKER) sh -c 'cmake -S firmware -B $(FW_BUILD) -G Ninja -DFW_VERSION=$(FW_VERSION) >/dev/null \
		&& cmake --build $(FW_BUILD) \
		&& $(FW_BUILD)/_deps/picotool/picotool partition create --quiet firmware/partitions.json $(FW_BUILD)/partitions.uf2'
	@echo "firmware $(FW_VERSION): $(FW_BUILD)/i75.uf2, $(FW_BUILD)/i75.bin"

# Check the frame decoders against the server's encoders, on this computer.
firmware-test:
	@mkdir -p $(FW_BUILD)
	c++ -std=c++20 -Wall -Wextra -o $(FW_BUILD)/decode_test firmware/test/decode_test.cpp && $(FW_BUILD)/decode_test

# First install on a board over USB. After this the server updates it.
flash:
	tools/flash.sh

# Settings of the connected board, any of: its panel, where the server is,
# and (WIFI=1) the network in secrets.py. For example
# `make config SIZE=128x128 WIFI=1`. SERVER (e.g. SERVER=192.168.1.10) is
# only needed for a server other than i75.localdomain.
config:
	$(PYTHON) tools/board.py config $(if $(SIZE),--panel $(SIZE)) $(if $(SERVER),--server $(SERVER)) $(if $(WIFI),--wifi)

show:
	$(PYTHON) tools/board.py show

# What the connected board logs: WiFi, errors, frames per second.
monitor:
	$(PYTHON) tools/board.py monitor
