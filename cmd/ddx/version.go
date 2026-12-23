package main

import "runtime/debug"

// resolveVersion picks the version ddx reports. A value stamped at build time
// (-X main.version=..., as make and goreleaser do) wins. Without one, as with
// "go install github.com/nicolasacchi/ddx/cmd/ddx@v0.4.0", the module version
// the Go toolchain recorded in the binary is used, so that install path
// reports v0.4.0 too rather than "dev".
func resolveVersion(stamped string, info *debug.BuildInfo, ok bool) string {
	if stamped != "" && stamped != "dev" {
		return stamped
	}
	if ok && info != nil && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}
