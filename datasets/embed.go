// Package datasets holds the datasets this worker image is built with, one directory per version.
package datasets

import "embed"

// FS holds <version>/<kind>.json for each version.
//
//go:embed v*
var FS embed.FS
