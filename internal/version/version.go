package version

import "strings"

// Version is the canonical Smoker release version baked into Central and Probe binaries.
// It can be overridden at build time via:
//   -ldflags="-X smoker/internal/version.Version=v1.4.1"
var Version = "v1.4.1"

// IsLegacyPlaceholder reports whether v is the old hardcoded "1.0.0" placeholder
// written by pre-v1.4.1 compose templates and setup.sh.
func IsLegacyPlaceholder(v string) bool {
	s := strings.ToLower(strings.TrimSpace(v))
	return s == "" || s == "1.0.0" || s == "v1.0.0"
}

// ResolveAgentVersion returns the effective probe version to report to Central.
// Legacy placeholder values ("", "1.0.0", "v1.0.0") fall back to the compiled binary Version
// so existing probes automatically report their true version immediately after updating.
func ResolveAgentVersion(envVal string) string {
	trimmed := strings.TrimSpace(envVal)
	if IsLegacyPlaceholder(trimmed) {
		return Version
	}
	return trimmed
}
