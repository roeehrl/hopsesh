#!/usr/bin/env bash
# Sourced by isolated native-app checks. A successful UI/PTY result does not
# qualify shutdown: the app must actually exit, rather than be left behind.
app_check_exit() {
  local app_pid=$1 app_binary=$2 app_log=$3
  for _ in $(seq 1 60); do
    if ! kill -0 "$app_pid" 2>/dev/null; then
      wait "$app_pid" 2>/dev/null || true
      return 0
    fi
    sleep 0.25
  done
  echo "native app did not exit normally after its quit request" >&2
  # Ask the Go runtime where it is stuck: SIGQUIT prints every goroutine to the log.
  kill -QUIT "$app_pid" 2>/dev/null || true
  sleep 2
  # All of them: the one holding a lock the others wait for may be the first printed.
  if grep -q '^SIGQUIT' "$app_log"; then
    sed -n '/^SIGQUIT/,$p' "$app_log" >&2
  else
    grep -v 'AssetFileServerFS' "$app_log" | tail -n 400 >&2
  fi
  # Failed check cleanup is restricted to this check's unique temporary binary.
  pkill -KILL -f "$app_binary" 2>/dev/null || true
  kill -KILL "$app_pid" 2>/dev/null || true
  wait "$app_pid" 2>/dev/null || true
  return 1
}
