//go:build windows

package services

// readHostDisk is only implemented for the Unix hosts the API runs on. On
// Windows it reports "unavailable" so the packages still build and test.
func readHostDisk() (total, used, free int64, percentage float64, ok bool) {
	return 0, 0, 0, 0, false
}
