package problemreports

import "regexp"

// reducedVersion is a browser's reduced version (Chrome/131.0.0.0): in a
// version field it is a version, though it reads as an address anywhere else.
var reducedVersion = regexp.MustCompile(`^[0-9]{1,4}\.0\.0\.0$`)

// SanitizeAppVersion is a manifest's appVersion as stored: a numeric version
// (or "dev") that no redaction rule would change, the server's own names
// included, else "unknown". An address, a host or a token is not a version,
// whatever its characters.
func SanitizeAppVersion(value string, names *ServerNames) string {
	if value == "dev" {
		return value
	}
	if typed := TypedString("version", value, names); typed != "" {
		return typed
	}
	return "unknown"
}
