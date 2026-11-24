MPREMOTE ?= .venv/bin/mpremote
CLIENT = client/log.py client/decode.py client/display.py client/main.py

.PHONY: setup server build test flash config client-test repl

setup:
	python3 -m venv .venv
	.venv/bin/pip install -q mpremote

# Run the display server here: control page on :8075, boards connect to :7575.
server:
	go run ./server/cmd/i75d

# Build the server binary, e.g. `make build GOOS=linux GOARCH=arm64` for a Pi.
build:
	GOOS=$(GOOS) GOARCH=$(GOARCH) go build -o i75d ./server/cmd/i75d

test:
	go test ./...

# First install of the client on a board over USB. After this the server
# keeps the board's code up to date over WiFi.
flash:
	$(MPREMOTE) cp $(CLIENT) client/secrets.py : + reset

# Tell the connected board its panel size and where the server is, e.g.
# `make config SIZE=128x128 SERVER=192.168.1.10`. Stored in config.py on the
# board, which nothing else overwrites.
config:
	@test -n "$(SIZE)" -a -n "$(SERVER)" || { echo "usage: make config SIZE=128x128 SERVER=192.168.1.10"; exit 1; }
	$(MPREMOTE) exec "f = open('config.py', 'w'); f.write('PANEL = \"$(SIZE)\"\\nSERVER = \"$(SERVER)\"\\n'); f.close()" + reset

# Check the board's frame decoders against the server's encoders.
client-test:
	$(MPREMOTE) cp client/decode.py : + run client/tests/test_decode.py

# Attach to the board's console (Ctrl-] to exit): fps, WiFi, errors.
repl:
	$(MPREMOTE) repl
