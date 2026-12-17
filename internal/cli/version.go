package cli

import "runtime/debug"

// version is stamped by the release build (-ldflags -X); a go install build carries the module version instead.
var version = ""

func Version() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}
