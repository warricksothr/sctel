#!/usr/bin/env bash
# Regenerate telemetryv1 from the .proto files of CIG's SDK, which are kept
# unmodified under proto/. They name no Go package, so it is given here.
#
# Needs protoc, protoc-gen-go v1.36.12 and protoc-gen-go-grpc v1.6.2. PROTOC
# overrides the protoc command.
set -euo pipefail
cd "$(dirname "$0")"
pkg=github.com/warricksothr/sctel/telemetryv1
api=sc/game/telemetry/v1/api.proto
types=sc/game/telemetry/v1/types.proto
opts="module=github.com/warricksothr/sctel,M$api=$pkg,M$types=$pkg"
${PROTOC:-protoc} -I proto \
    --go_out=. --go_opt="$opts" \
    --go-grpc_out=. --go-grpc_opt="$opts" \
    "$api" "$types"
