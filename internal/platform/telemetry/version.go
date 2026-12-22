package telemetry

import "runtime/debug"

// Build metadata stamped via -ldflags at release build time.
var (
	version   = ""
	commit    = ""
	buildTime = ""
)

// BuildInfo reports the binary's version, VCS commit and build timestamp.
type BuildInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit,omitempty"`
	BuildTime string `json:"build_time,omitempty"`
}

// Info returns the build metadata stamped via -ldflags, falling back to the
// VCS revision recorded by the Go toolchain and "devel".
func Info() BuildInfo {
	c := commit
	if c == "" {
		if info, ok := debug.ReadBuildInfo(); ok {
			for _, s := range info.Settings {
				if s.Key == "vcs.revision" && s.Value != "" {
					c = s.Value
					break
				}
			}
		}
	}
	v := version
	if v == "" {
		if len(c) >= 12 {
			v = c[:12]
		} else if c != "" {
			v = c
		} else {
			v = "devel"
		}
	}
	return BuildInfo{
		Version:   v,
		Commit:    c,
		BuildTime: buildTime,
	}
}

// Version returns the release version or VCS revision stamped into the binary,
// falling back to "devel".
func Version() string {
	return Info().Version
}
