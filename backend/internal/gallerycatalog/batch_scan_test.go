package gallerycatalog

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAutoRegisterBatchSourceCoalescesAndRescansAfterRetry(t *testing.T) {
	s := testService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	root := t.TempDir()
	picture(t, root, "first.png")
	must(t, s.exec(ctx, `INSERT INTO crawl_batches(id,status,output_dir,concurrency,max_tasks,created_at,updated_at,finished_at) VALUES('batch','succeeded',?,1,10,1,1,1)`, root))
	source, err := s.RegisterBatchSource(ctx, "batch", root, "Batch", false)
	must(t, err)
	sid := str(source, "source_id")

	walked, unblock := make(chan struct{}), make(chan struct{})
	defer close(unblock)
	checks := 0
	_, prior, err := s.startScan(ctx, sid, func(ctx context.Context) error {
		checks++
		if checks == 2 { // pause after the original tree has been read, before its commit
			close(walked)
			select {
			case <-unblock:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	})
	must(t, err)
	select {
	case <-walked:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if source, err := s.AutoRegisterBatchSource(ctx, "batch", root, "Batch", false); err != nil || source != nil {
		t.Fatalf("duplicate completion should reuse the scan: %v, %v", source, err)
	}

	picture(t, root, "retry.png")
	must(t, s.exec(ctx, "UPDATE crawl_batches SET finished_at=? WHERE id='batch'", now()))
	waiting, stop := context.WithTimeout(ctx, 30*time.Millisecond)
	_, err = s.AutoRegisterBatchSource(waiting, "batch", root, "Batch", false)
	stop()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("retry callback should wait for the older scan: %v", err)
	}

	result := make(chan error, 1)
	go func() {
		_, err := s.AutoRegisterBatchSource(ctx, "batch", root, "Batch", false)
		result <- err
	}()
	unblock <- struct{}{}
	must(t, <-result)
	s.mu.Lock()
	rescan := s.scans[sid]
	s.mu.Unlock()
	if rescan == prior {
		t.Fatal("retry callback did not schedule a fresh scan")
	}
	select {
	case <-rescan.done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, err = s.AutoRegisterBatchSource(ctx, "batch", root, "Batch", false)
	must(t, err)
	s.mu.Lock()
	latest := s.scans[sid]
	s.mu.Unlock()
	if latest != rescan {
		t.Fatal("duplicate retry completion scheduled another scan")
	}
	imageAt(t, s, sid, "retry.png")
}
