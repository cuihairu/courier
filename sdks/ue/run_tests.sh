#!/bin/sh
# UE-side zero-dependency test entry: ISO C++17 compiled standalone (no engine dependencies), run directly with g++.
# Usage: sh sdks/ue/run_tests.sh
# Note: the UE engine integration surface (HttpModule adapter, UObject wrappers, .uplugin) is out of this script's scope;
#     it needs a device/engine environment; what is verified here is the platform-independent contract/core/service logic layer.
set -e
cd "$(dirname "$0")"

CXX="${CXX:-g++}"
FLAGS="-std=c++17 -Wall -Wextra"
OUT="$(mktemp -d)"
trap 'rm -rf "$OUT"' EXIT

run() {
    name="$1"
    shift
    printf '== %s\n' "$name"
    "$CXX" $FLAGS "$@" -o "$OUT/$name"
    "$OUT/$name"
}

run contract contract/contract_test.cpp -Icontract
run json core/json_test.cpp -Icore -Icontract
run core core/core_test.cpp -Icore -Icontract
run lifecycle core/lifecycle_test.cpp -Icore -Icontract
run token_store core/token_store_test.cpp -Icore -Icontract
run service service/service_test.cpp -Iservice -Icore -Icontract
run service2 service/service2_test.cpp -Iservice -Icore -Icontract
run stream service/sse_stream_test.cpp -Iservice -Icore -Icontract
