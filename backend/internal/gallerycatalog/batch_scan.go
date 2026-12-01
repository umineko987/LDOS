package gallerycatalog

import "context"

// StartBatchScan refreshes the source that owns the batch output. A scan from
// this terminal round is reused; an older scan cannot cover newly written files.
// The newly requested scan runs in the background.
func (s *Service) StartBatchScan(ctx context.Context, sourceID string, finished float64) error {
	return s.ensureBatchScan(ctx, sourceID, finished)
}
