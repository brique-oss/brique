#!/bin/sh
set -eu

if [ "$#" -ne 1 ]; then
    printf '%s\n' 'expected exactly one argument: check or run' >&2
    exit 2
fi

case "$1" in
    check)
        read -r digest < /opt/brique/wrappers.digest
        exec /opt/brique/runtime/bin/brique -root_path /var/lib/brique/instance/root \
            -prepared_wrappers /opt/brique/wrappers.json \
            -prepared_wrappers_digest "$digest" -check_prepared_wrappers
        ;;
    run)
        exec /opt/brique/runtime/bin/brique-launcher deployment container serve
        ;;
    *)
        printf '%s\n' 'expected check or run' >&2
        exit 2
        ;;
esac
