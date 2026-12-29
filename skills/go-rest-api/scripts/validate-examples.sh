#!/bin/sh
set -eu
case "$#:$*" in
    0:|1:-race) ;;
    *) printf '%s\n' 'usage: sh validate-examples.sh [-race]' >&2; exit 2 ;;
esac
export GOWORK=off
cd "$(dirname "$0")/../assets"
for module in catalog orders results; do
    (
        cd "$module"
        unformatted=$(gofmt -l .)
        if [ -n "$unformatted" ]; then
            printf 'gofmt: %s\n' "$unformatted" >&2
            exit 1
        fi
        go test "$@" ./...
        go vet ./...
    )
done
