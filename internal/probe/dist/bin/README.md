# internal/probe/dist/bin

`scripts/build-probe.sh` writes ferrybox-probe for Linux (amd64 and arm64, gzipped) to this folder, and `dist.go`
embeds it into the ferrybox binary. The programs are not committed; without them ferrybox says that this build has no probe.
