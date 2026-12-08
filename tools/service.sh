#!/bin/sh
# Runs the display server in the background on a Mac, as a launchd agent:
#   tools/service.sh start    build it and start it, now and at every login
#   tools/service.sh stop     stop it, and keep it from starting at login
#   tools/service.sh restart  rebuild and start again
#   tools/service.sh status   whether it is running
#   tools/service.sh logs     follow its log
# Settings and config.yaml are in data/, the log is data/i75d.log.
set -eu

repo=$(cd "$(dirname "$0")/.." && pwd)
label=com.github.gouthamve.i75d
plist="$HOME/Library/LaunchAgents/$label.plist"
domain="gui/$(id -u)"
log="$repo/data/i75d.log"

loaded() { launchctl print "$domain/$label" >/dev/null 2>&1; }

start() {
	echo "building i75d"
	(cd "$repo" && go build -o i75d ./server/cmd/i75d)
	mkdir -p "$repo/data" "$(dirname "$plist")"
	# launchd starts programs with a bare PATH; gcx, for the Grafana
	# screens, is usually in one of these.
	cat >"$plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>$label</string>
	<key>ProgramArguments</key>
	<array>
		<string>$repo/i75d</string>
		<string>-data</string><string>$repo/data</string>
		<string>-firmware</string><string>$repo/firmware/build/i75.bin</string>
	</array>
	<key>WorkingDirectory</key><string>$repo</string>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key><string>/opt/homebrew/bin:/usr/local/bin:$HOME/.local/share/mise/shims:$HOME/go/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>
	</dict>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><true/>
	<key>StandardOutPath</key><string>$log</string>
	<key>StandardErrorPath</key><string>$log</string>
</dict>
</plist>
EOF
	if loaded; then
		launchctl bootout "$domain/$label"
		while loaded; do sleep 0.2; done
	fi
	launchctl bootstrap "$domain" "$plist"
	for _ in $(seq 50); do
		if curl -fs -o /dev/null http://localhost:8075/; then
			echo "running: http://localhost:8075 (log: $log)"
			return
		fi
		sleep 0.2
	done
	echo "started, but the control page is not answering yet; see $log" >&2
	exit 1
}

stop() {
	if loaded; then
		launchctl bootout "$domain/$label"
	fi
	rm -f "$plist"
	echo "stopped"
}

status() {
	if ! loaded; then
		echo "not running"
		exit 1
	fi
	pid=$(launchctl print "$domain/$label" | awk '$1 == "pid" {print $3}')
	if [ -n "$pid" ]; then
		echo "running, pid $pid: http://localhost:8075"
	else
		echo "loaded but not running (crashing?); see $log"
		exit 1
	fi
}

case "${1:-}" in
start | restart) start ;;
stop) stop ;;
status) status ;;
logs) touch "$log" && tail -n 50 -f "$log" ;;
*)
	echo "usage: $0 start|stop|restart|status|logs" >&2
	exit 2
	;;
esac
