//go:build !windows

package services

import "syscall"

func readHostDisk() (
	total int64,
	used int64,
	free int64,
	percentage float64,
	ok bool,
) {
	var stat syscall.Statfs_t

	if err := syscall.Statfs("/", &stat); err != nil {
		return 0, 0, 0, 0, false
	}

	blockSize := uint64(stat.Bsize)

	totalBytes := stat.Blocks * blockSize
	freeBytes := stat.Bavail * blockSize

	if freeBytes > totalBytes {
		freeBytes = totalBytes
	}

	usedBytes := totalBytes - freeBytes

	total = int64(totalBytes)
	free = int64(freeBytes)
	used = int64(usedBytes)

	if totalBytes > 0 {
		percentage =
			float64(usedBytes) * 100 /
				float64(totalBytes)
	}

	return total, used, free, percentage, true
}
