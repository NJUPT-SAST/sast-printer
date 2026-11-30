package api

import (
	"context"
	"fmt"
	"slices"
	"strings"

	larkbitable "github.com/larksuite/oapi-sdk-go/v3/service/bitable/v1"
)

func bitableCondition(field, operator string, values ...string) *larkbitable.Condition {
	return larkbitable.NewConditionBuilder().FieldName(field).Operator(operator).Value(values).Build()
}

func (s *bitableJobStore) searchJobs(ctx context.Context, conditions []*larkbitable.Condition, sort []*larkbitable.Sort, visit func(*larkbitable.AppTableRecord) bool) error {
	filter := larkbitable.NewFilterInfoBuilder().Conjunction("and").Conditions(conditions).Build()
	if len(conditions) == 0 {
		filter = nil
	}
	return s.searchJobsWithFilter(ctx, filter, sort, visit)
}

func (s *bitableJobStore) searchJobStatuses(ctx context.Context, conditions []*larkbitable.Condition, statuses []string, visit func(*larkbitable.AppTableRecord)) error {
	var statusConditions []*larkbitable.Condition
	for _, status := range statuses {
		statusConditions = append(statusConditions, bitableCondition(bitableFieldStatus, "is", status))
	}
	or := larkbitable.NewChildrenFilterBuilder().Conjunction("or").Conditions(statusConditions).Build()
	filter := larkbitable.NewFilterInfoBuilder().Conjunction("and").Children([]*larkbitable.ChildrenFilter{or})
	if len(conditions) > 0 {
		filter.Conditions(conditions)
	}
	return s.searchJobsWithFilter(ctx, filter.Build(), nil, func(item *larkbitable.AppTableRecord) bool {
		if slices.Contains(statuses, strings.TrimSpace(fieldAsString(item.Fields[bitableFieldStatus]))) {
			visit(item)
		}
		return true
	})
}

func (s *bitableJobStore) searchJobsWithFilter(ctx context.Context, filter *larkbitable.FilterInfo, sort []*larkbitable.Sort, visit func(*larkbitable.AppTableRecord) bool) error {
	body := larkbitable.NewSearchAppTableRecordReqBodyBuilder()
	if filter != nil {
		body.Filter(filter)
	}
	if len(sort) > 0 {
		body.Sort(sort)
	}

	pageToken := ""
	for {
		req := larkbitable.NewSearchAppTableRecordReqBuilder().
			AppToken(s.appToken).TableId(s.tableID).
			UserIdType(larkbitable.UserIdTypeSearchAppTableRecordOpenId).
			PageSize(500).Body(body.Build())
		if pageToken != "" {
			req.PageToken(pageToken)
		}
		pageCtx, cancel := context.WithTimeout(ctx, s.timeout)
		resp, err := s.client.Bitable.AppTableRecord.Search(pageCtx, req.Build())
		cancel()
		if err != nil {
			return fmt.Errorf("bitable search records: %w", err)
		}
		if resp == nil {
			return fmt.Errorf("empty bitable search response")
		}
		if !resp.Success() || resp.Data == nil {
			return fmt.Errorf("bitable search records: code=%d msg=%s request_id=%s", resp.Code, resp.Msg, resp.RequestId())
		}
		for _, item := range resp.Data.Items {
			if item != nil && !visit(item) {
				return nil
			}
		}
		if resp.Data.HasMore == nil || !*resp.Data.HasMore {
			return nil
		}
		if resp.Data.PageToken == nil || *resp.Data.PageToken == "" || *resp.Data.PageToken == pageToken {
			return fmt.Errorf("bitable search returned an invalid next page token")
		}
		pageToken = *resp.Data.PageToken
	}
}

func (s *bitableJobStore) findOwnedJob(ctx context.Context, user feishuUserInfo, jobID string) (*larkbitable.AppTableRecord, error) {
	var owned *larkbitable.AppTableRecord
	err := s.searchJobs(ctx, []*larkbitable.Condition{
		bitableCondition(bitableFieldJobID, "is", jobID),
	}, nil, func(item *larkbitable.AppTableRecord) bool {
		if strings.TrimSpace(fieldAsString(item.Fields[bitableFieldJobID])) == jobID && isOwnedByUser(item.Fields, user) {
			owned = item
			return false
		}
		return true
	})
	return owned, err
}
