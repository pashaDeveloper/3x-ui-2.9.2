#!/bin/sh
case $1 in
    amd64)
        FNAME="amd64"
        ;;
    i386)
        FNAME="i386"
        ;;
    armv8 | arm64 | aarch64)
        FNAME="arm64"
        ;;
    armv7 | arm | arm32)
        FNAME="arm32"
        ;;
    armv6)
        FNAME="armv6"
        ;;
    *)
        FNAME="amd64"
        ;;
esac
mkdir -p build/bin
CGO_ENABLED=0 go run ./internal/xraybuild "build/bin/xray-linux-${FNAME}" || exit 1
cd build/bin
curl -sfLRO https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geoip.dat
curl -sfLRO https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geosite.dat
curl -sfLRo geoip_IR.dat https://github.com/chocolate4u/Iran-v2ray-rules/releases/latest/download/geoip.dat
curl -sfLRo geosite_IR.dat https://github.com/chocolate4u/Iran-v2ray-rules/releases/latest/download/geosite.dat
curl -sfLRo geoip_RU.dat https://github.com/runetfreedom/russia-v2ray-rules-dat/releases/latest/download/geoip.dat
curl -sfLRo geosite_RU.dat https://github.com/runetfreedom/russia-v2ray-rules-dat/releases/latest/download/geosite.dat
cd ../../
