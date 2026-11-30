package api

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"goprint/config"

	larkbitable "github.com/larksuite/oapi-sdk-go/v3/service/bitable/v1"
)

func InitJobRetention(ctx context.Context, cfg *config.Config) {
	if !cfg.JobStore.Enabled {
		return
	}
	store, err := newBitableJobStore(cfg)
	if err != nil {
		log.Printf("[job-retention] initialize store: %v", err)
		return
	}
	go func() {
		// Wait for the next daily sweep so rolling out a release does not run two sweeps.
		zone := time.FixedZone("Asia/Shanghai", 8*60*60)
		for {
			now := time.Now().In(zone)
			next := time.Date(now.Year(), now.Month(), now.Day(), 3, 0, 0, 0, zone)
			if !next.After(now) {
				next = next.AddDate(0, 0, 1)
			}
			timer := time.NewTimer(time.Until(next))
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}

			runCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
			count, err := store.pruneJobHistory(runCtx, jobRetentionCutoff(next))
			cancel()
			if err != nil {
				log.Printf("[job-retention] deleted %d records before failure: %v", count, err)
			} else {
				log.Printf("[job-retention] deleted %d records older than three months", count)
			}
		}
	}()
}

func jobRetentionCutoff(now time.Time) time.Time {
	first := time.Date(now.Year(), now.Month()-3, 1, now.Hour(), now.Minute(), now.Second(), now.Nanosecond(), now.Location())
	lastDay := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(now.Day(), lastDay)-1)
}

func stalePrintRecord(item *larkbitable.AppTableRecord, cutoff time.Time) bool {
	if item.RecordId == nil || *item.RecordId == "" {
		return false
	}
	jobID, err := strconv.Atoi(fieldAsString(item.Fields[bitableFieldJobID]))
	if err != nil || jobID <= 0 {
		return false
	}
	submittedValue := item.Fields[bitableFieldSubmittedAt]
	submitted, ok := fieldAsTime(submittedValue)
	if text, isText := submittedValue.(string); isText {
		if local, err := time.ParseInLocation("2006-01-02 15:04", strings.TrimSpace(text), cutoff.Location()); err == nil {
			submitted, ok = local, true
		}
	}
	// Wrong timestamp units can decode as a date in 1970. Preserve those rows.
	return ok && submitted.Year() >= 2000 && submitted.Before(cutoff)
}

func (s *bitableJobStore) pruneJobHistory(ctx context.Context, cutoff time.Time) (int, error) {
	// Collect record IDs first. Deleting a page while paginating can skip subsequent rows.
	seen := make(map[string]bool)
	var ids []string
	err := s.searchJobs(ctx, nil, nil, func(item *larkbitable.AppTableRecord) bool {
		if stalePrintRecord(item, cutoff) && !seen[*item.RecordId] {
			ids = append(ids, *item.RecordId)
			seen[*item.RecordId] = true
		}
		return true
	})
	if err != nil {
		return 0, err
	}
	deleted := 0
	for batch := range slices.Chunk(ids, 100) {
		request := larkbitable.NewBatchDeleteAppTableRecordReqBuilder().
			AppToken(s.appToken).TableId(s.tableID).
			Body(larkbitable.NewBatchDeleteAppTableRecordReqBodyBuilder().Records(batch).Build()).
			Build()
		batchCtx, cancel := context.WithTimeout(ctx, s.timeout)
		resp, err := s.client.Bitable.AppTableRecord.BatchDelete(batchCtx, request)
		cancel()
		if err != nil {
			return deleted, fmt.Errorf("delete old bitable records: %w", err)
		}
		if resp == nil {
			return deleted, fmt.Errorf("empty bitable batch deletion response")
		}
		if !resp.Success() {
			return deleted, fmt.Errorf("bitable batch deletion failed: code=%d request_id=%s", resp.Code, resp.RequestId())
		}
		before := deleted
		if resp.Data != nil {
			for _, result := range resp.Data.Records {
				if result != nil && result.Deleted != nil && *result.Deleted {
					deleted++
				}
			}
		}
		if confirmed := deleted - before; confirmed != len(batch) {
			return deleted, fmt.Errorf("bitable confirmed %d of %d deletions", confirmed, len(batch))
		}
	}
	return deleted, nil
}
