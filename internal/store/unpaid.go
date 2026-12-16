package store

import (
	"context"
	"time"
)

// UnpaidBefore lists app requests still waiting on their shipping payment that
// were made before cutoff, oldest first, at most limit of them. Imported
// requests never wait on a card payment here, so they're left out.
// swag_requests_status_idx (status, created_at) keeps it to an index scan.
func (s *Store) UnpaidBefore(ctx context.Context, cutoff time.Time, limit int) ([]*Request, error) {
	return s.listRequests(ctx, requestSelect+` WHERE r.status = 'awaiting_payment' AND r.source = 'app' AND r.created_at < $1
		ORDER BY r.created_at, r.id LIMIT $2`, cutoff, limit)
}
