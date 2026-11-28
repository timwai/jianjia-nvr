#!/bin/sh
set -eu
if [ "$#" -eq 0 ]; then
    set -- jianjia-nvr -config /config/jianjia-nvr.yaml
fi
case "$1" in
    -*) set -- jianjia-nvr "$@" ;;
esac
if [ "$1" = jianjia-nvr ] && [ ! -e /config/jianjia-nvr.yaml ]; then
    umask 077
    mkdir -p /config
    cp /usr/share/jianjia-nvr/default.yaml /config/jianjia-nvr.yaml
fi
exec "$@"
