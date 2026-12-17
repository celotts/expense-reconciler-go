package ports

import "context"

// FileStorage stores originals byte-for-byte.
type FileStorage interface {
	Save(ctx context.Context, tenantID, batchID, docID, fileName string, data []byte) (path string, err error)
	Read(ctx context.Context, path string) ([]byte, error)
	Delete(ctx context.Context, path string) error
}
