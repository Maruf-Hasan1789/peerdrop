package domain

type FileMetadata struct {
	ID       string `json:"id"`
	FileName string `json:"file_name"`
	FileSize int64  `json:"file_size"`
	// Received is how much is already here from an interrupted transfer.
	Received int64 `json:"received"`
}
