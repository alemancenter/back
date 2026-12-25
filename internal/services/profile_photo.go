package services

import (
	"path"
	"strings"
)

// IsOwnedProfilePhoto reports whether a stored path is a photo uploaded through
// the profile form. Nothing else may be deleted when a member changes photo.
func IsOwnedProfilePhoto(storedPath string) bool {
	clean := path.Clean(normalizeLegacyPath(strings.TrimSpace(storedPath)))
	return strings.HasPrefix(clean, "profiles/")
}
