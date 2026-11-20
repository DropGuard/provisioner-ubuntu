#!/usr/bin/env bash

TITLE="${1:-Antigravity}"
MSG="${2:-Task completed}"

# Desktop notification over OSC 777. Terminated with ST (ESC \) rather than
# BEL so the terminal does not also ring the bell.
if [ -w /dev/tty ]; then
    printf "\x1b]777;notify;%s;%s\x1b\\\\" "$TITLE" "$MSG" > /dev/tty 2>/dev/null || true
fi
