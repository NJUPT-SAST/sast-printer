#!/usr/bin/env bash
set -euo pipefail

export XDG_RUNTIME_DIR=/tmp/runtime-root
mkdir -p "${XDG_RUNTIME_DIR}"
chmod 700 "${XDG_RUNTIME_DIR}"

mkdir -p /root/.config/Kingsoft

display_ready() {
  DISPLAY="${DISPLAY}" xdpyinfo >/dev/null 2>&1
}

wait_for_display() {
  local attempts=0
  while [ "${attempts}" -lt 50 ]; do
    if display_ready; then
      return 0
    fi
    attempts=$((attempts + 1))
    sleep 0.2
  done
  return 1
}

start_display() {
  if display_ready; then
    return 0
  fi

  # Docker restarts preserve a container's writable layer. If Xorg/Xvfb died
  # uncleanly, their lock and socket can survive and prevent the next start.
  # This /tmp directory is private to the container, so stale display files
  # can be removed once the display probe confirms no server is usable.
  local display_number="${DISPLAY#:}"
  display_number="${display_number%%.*}"
  case "${display_number}" in
    ''|*[!0-9]*)
      echo "invalid DISPLAY value: ${DISPLAY}" >&2
      return 1
      ;;
  esac
  rm -f "/tmp/.X${display_number}-lock" "/tmp/.X11-unix/X${display_number}"

  Xorg "${DISPLAY}" -config /etc/X11/dummy.conf >/tmp/xorg.log 2>&1 &
  local xorg_pid=$!
  if wait_for_display; then
    return 0
  fi
  kill "${xorg_pid}" 2>/dev/null || true
  wait "${xorg_pid}" 2>/dev/null || true

  rm -f "/tmp/.X${display_number}-lock" "/tmp/.X11-unix/X${display_number}"
  Xvfb "${DISPLAY}" -screen 0 1280x1024x24 -nolisten tcp >/tmp/xvfb.log 2>&1 &
  local xvfb_pid=$!
  if wait_for_display; then
    return 0
  fi
  kill "${xvfb_pid}" 2>/dev/null || true
  wait "${xvfb_pid}" 2>/dev/null || true
  echo "failed to start X11 display ${DISPLAY}" >&2
  return 1
}

start_display

if [ -z "${DBUS_SESSION_BUS_ADDRESS:-}" ]; then
  dbus-launch --sh-syntax > /tmp/dbus.env
  # shellcheck disable=SC1091
  . /tmp/dbus.env
fi

# Optional: mount a pre-accepted Office.conf to bypass first-run EULA dialog.
if [ -f /app/Office.conf ] && [ ! -f /root/.config/Kingsoft/Office.conf ]; then
  cp /app/Office.conf /root/.config/Kingsoft/Office.conf
fi

if [ -d /usr/local/share/fonts/custom ]; then
  fc-cache -f /usr/local/share/fonts/custom >/tmp/fc-cache-custom.log 2>&1 || true
fi

exec "$@"
