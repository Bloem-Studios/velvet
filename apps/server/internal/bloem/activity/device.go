// Package activity records and reports who is watching what.
package activity

import "strings"

// DeviceLabel turns a browser User-Agent into a short human label such as
// "Chrome on Windows". Unrecognised agents fall back to their first product
// token ("curl/8.0" becomes "curl"); an empty agent yields "".
func DeviceLabel(userAgent string) string {
	ua := strings.TrimSpace(userAgent)
	if ua == "" {
		return ""
	}
	// Order matters: several browsers also advertise Chrome/ and Safari/.
	if strings.Contains(ua, "OculusBrowser/") {
		return "Quest Browser"
	}
	var browser string
	switch {
	case strings.Contains(ua, "SamsungBrowser/"):
		browser = "Samsung Internet"
	case strings.Contains(ua, "Edg/"), strings.Contains(ua, "EdgiOS/"):
		browser = "Edge"
	case strings.Contains(ua, "Firefox/"), strings.Contains(ua, "FxiOS/"):
		browser = "Firefox"
	case strings.Contains(ua, "Chrome/"), strings.Contains(ua, "CriOS/"):
		browser = "Chrome"
	case strings.Contains(ua, "Version/") && strings.Contains(ua, "Safari/"):
		browser = "Safari"
	default:
		return productToken(ua)
	}
	// iPhone/iPad UAs also say "like Mac OS X" and Android says "Linux", so
	// the more specific platforms are checked first.
	var os string
	switch {
	case strings.Contains(ua, "Windows"):
		os = "Windows"
	case strings.Contains(ua, "iPhone"):
		os = "iPhone"
	case strings.Contains(ua, "iPad"):
		os = "iPad"
	case strings.Contains(ua, "Android"):
		os = "Android"
	case strings.Contains(ua, "Mac OS X"):
		os = "macOS"
	case strings.Contains(ua, "Linux"):
		os = "Linux"
	}
	if os == "" {
		return browser
	}
	return browser + " on " + os
}

func productToken(ua string) string {
	if i := strings.IndexAny(ua, "/ "); i >= 0 {
		return ua[:i]
	}
	return ua
}
