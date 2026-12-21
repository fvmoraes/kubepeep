#!/bin/sh
set -eu
if [ "$#" -ne 4 ]; then
  echo "usage: sh verify-pilot.sh PACKAGE BUNDLE EXPECTED_COMMIT TRUSTED_ROOT" >&2
  exit 2
fi
case "$3" in *[!0-9a-f]*) exit 2 ;; esac
[ "${#3}" = 40 ] || exit 2
[ -n "$4" ] || exit 2
exec gh attestation verify "$1" --bundle "$2" \
  --repo fvmoraes/kubepeep \
  --signer-workflow fvmoraes/kubepeep/.github/workflows/provenance-pilot.yml \
  --source-digest "$3" --deny-self-hosted-runners --custom-trusted-root "$4"
