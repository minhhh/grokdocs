//go:build !darwin && !linux

package ingest

import "os"

func extractStatMetadata(_ os.FileInfo) (statMetadata, bool) {
	return statMetadata{}, false
}
