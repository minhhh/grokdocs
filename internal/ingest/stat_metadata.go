package ingest

import "github.com/minhhh/grokdocs/internal/project"

// statMetadata holds filesystem metadata used to detect unchanged files without reading them.
type statMetadata struct {
	MtimeNs int64
	CtimeNs int64
	Inode   int64
	Device  int64
}

// hasUsableStatMetadata reports whether a stored FileRecord has populated stat metadata.
// Rows migrated from older schemas have zero inode and device and are treated as missing metadata.
func hasUsableStatMetadata(record *project.FileRecord) bool {
	return record != nil && (record.Inode != 0 || record.Device != 0)
}

func (m statMetadata) matches(record *project.FileRecord, size int64) bool {
	return record.Size == size &&
		record.MtimeNs == m.MtimeNs &&
		record.CtimeNs == m.CtimeNs &&
		record.Inode == m.Inode &&
		record.Device == m.Device
}
