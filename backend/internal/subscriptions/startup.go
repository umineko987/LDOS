package subscriptions

import (
	"context"
	"database/sql"
	"time"
)

const overdueAge = 7 * 24 * time.Hour

// All datasets share a site lane. Only the holder of busy reads/writes the
// cooldown and the stop signal for unattended checks.
type siteChecks struct {
	busy    chan struct{}
	next    time.Time
	blocked bool
}

func (s *Service) setAutoCheck(ctx context.Context, datasetID string, enabled bool) error {
	if err := s.requireDataset(ctx, datasetID); err != nil {
		return err
	}
	query := `DELETE FROM dataset_subscription_startup WHERE dataset_id=?`
	if enabled {
		query = `INSERT INTO dataset_subscription_startup(dataset_id) VALUES(?) ON CONFLICT DO NOTHING`
	}
	if err := s.deps.Store.WriteTransaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, query, datasetID)
		return err
	}); err != nil {
		return err
	}
	s.publishSubscriptionsUpdated(datasetID, "", "updated")
	return nil
}

// Only resume established subscriptions. A deferred or changed source needs
// an explicit baseline, and an authorization failure needs user intervention.
func (s *Service) checkOverdueOnStartup() error {
	now := nowTS()
	rows, err := s.deps.Store.QueryRows(s.ctx, `SELECT s.* FROM dataset_subscriptions s
		JOIN dataset_subscription_startup a ON a.dataset_id=s.dataset_id
		JOIN datasets d ON d.id=s.dataset_id AND d.lifecycle_state='active'
		WHERE s.enabled=1 AND s.baseline_state='ready' AND s.last_checked_at<=?
		AND s.last_check_status!='auth_required'
		AND NOT EXISTS (SELECT 1 FROM dataset_subscriptions recent WHERE recent.site=s.site
			AND recent.last_check_status='rate_limited' AND recent.last_checked_at>?)
		ORDER BY s.last_checked_at, s.id`, now-overdueAge.Seconds(), now-time.Hour.Seconds())
	if err != nil {
		return err
	}
	byDataset := make(map[string][]Subscription)
	for _, row := range rows {
		sub := projectSubscription(row)
		byDataset[sub.DatasetID] = append(byDataset[sub.DatasetID], sub)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for datasetID, targets := range byDataset {
		if !s.stopping && s.activeJobs[datasetID] == nil {
			s.startCheckLocked(datasetID, targets, "startup")
		}
	}
	return nil
}
