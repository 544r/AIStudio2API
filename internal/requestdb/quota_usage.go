package requestdb

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Mag1cFall/AIStudio2API/internal/api"
)

// attemptBucketMS 是账号×模型消耗预聚合的时间桶粒度（30 分钟）
const attemptBucketMS = int64(30 * time.Minute / time.Millisecond)

// quotaDetailRetention 是尝试明细保留时长，预聚合桶仍按 90 天保留
const quotaDetailRetention = 30 * 24 * time.Hour

// quotaAttemptSchema 是尝试级账号×模型消耗的表结构，与原有 requests 表在同一事务写入
const quotaAttemptSchema = `
CREATE TABLE IF NOT EXISTS attempt_rollups (
 bucket INTEGER NOT NULL, account TEXT NOT NULL, model TEXT NOT NULL, kind TEXT NOT NULL,
 attempts INTEGER NOT NULL, input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0, total_tokens INTEGER NOT NULL DEFAULT 0,
 last_time INTEGER NOT NULL, PRIMARY KEY (bucket, account, model, kind)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS attempt_rollups_account_bucket ON attempt_rollups(account, bucket);
CREATE TABLE IF NOT EXISTS attempt_records (
 id TEXT NOT NULL, seq INTEGER NOT NULL, time INTEGER NOT NULL, account TEXT NOT NULL, model TEXT NOT NULL,
 status INTEGER NOT NULL, kind TEXT NOT NULL, error TEXT NOT NULL, PRIMARY KEY (id, seq)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS attempt_records_time ON attempt_records(time);
CREATE INDEX IF NOT EXISTS attempt_records_account_time ON attempt_records(account, time);
`

// attemptKindOf 把状态码归类：succeeded、429、503、4xx 非 429 输入拒绝、其他错误、取消
func attemptKindOf(status int, isWinner bool) string {
	if status == http.StatusTooManyRequests {
		return "429"
	}
	if status == http.StatusServiceUnavailable {
		return "503"
	}
	if isWinner && status < http.StatusBadRequest && status != 499 {
		return "ok"
	}
	if status == 499 {
		return "canceled"
	}
	if status >= 400 && status < 500 {
		return "reject"
	}
	return "other"
}

// classifyAttemptError 从未返回精确状态码的旧记录 error 文本中兜底识别 429 / 503
func attemptStatusFromError(status int, errText string) int {
	if status != 0 {
		return status
	}
	lower := strings.ToLower(errText)
	switch {
	case strings.Contains(lower, "429"), strings.Contains(lower, "usage limit"):
		return http.StatusTooManyRequests
	case strings.Contains(lower, "503"), strings.Contains(lower, "unavailable"), strings.Contains(lower, "overloaded"):
		return http.StatusServiceUnavailable
	default:
		return 502
	}
}

// writeAttemptRollups 把一次请求拆成各账号×模型的真实尝试写入新表；winner 为最终完成该请求的账号（无则为空）
func writeAttemptRollups(tx *sql.Tx, row Row) error {
	if row.Model == "" {
		return nil
	}
	bucket := (row.Time.UnixMilli() / attemptBucketMS) * attemptBucketMS
	type attemptEntry struct {
		account string
		status  int
		kind    string
		errText string
	}
	entries := make([]attemptEntry, 0, len(row.Attempts)+1)
	for _, attempt := range row.Attempts {
		if attempt.Account == "" {
			continue
		}
		status := attemptStatusFromError(attempt.Status, attempt.Error)
		entries = append(entries, attemptEntry{account: attempt.Account, status: status, kind: attemptKindOf(status, false), errText: attempt.Error})
	}
	if row.Account != "" {
		entries = append(entries, attemptEntry{account: row.Account, status: row.Status, kind: attemptKindOf(row.Status, true), errText: row.Error})
	}
	seq := 0
	for _, item := range entries {
		seq++
		_, err := tx.Exec(`INSERT INTO attempt_rollups (bucket, account, model, kind, attempts, last_time)
 VALUES (?,?,?,?,1,?) ON CONFLICT(bucket, account, model, kind) DO UPDATE SET attempts=attempts+1, last_time=MAX(last_time, excluded.last_time)`,
			bucket, item.account, row.Model, item.kind, row.Time.UnixMilli())
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO attempt_records (id, seq, time, account, model, status, kind, error) VALUES (?,?,?,?,?,?,?,?)`,
			row.ID, seq, row.Time.UnixMilli(), item.account, row.Model, item.status, item.kind, item.errText); err != nil {
			return err
		}
		// 只有最终给出回答的那个账号才有对应的输出 token 统计（失败尝试的上游 token 未被上游返回）
		if item.account == row.Account && row.TotalTokens > 0 {
			if _, err := tx.Exec(`UPDATE attempt_rollups SET input_tokens=input_tokens+?, output_tokens=output_tokens+?, total_tokens=total_tokens+? WHERE bucket=? AND account=? AND model=? AND kind=?`,
				row.InputTokens, row.ReasoningTokens+row.ReplyTokens, row.TotalTokens, bucket, item.account, row.Model, item.kind); err != nil {
				return err
			}
		}
	}
	return nil
}

// QuotaUsage 查询时间段内的尝试级账号×模型用量矩阵、时段桶与尝试明细
func (store *Store) QuotaUsage(ctx context.Context, query api.QuotaUsageQuery) (api.QuotaUsageReport, error) {
	fromMS, toMS := query.From.UnixMilli(), query.To.UnixMilli()
	report := api.QuotaUsageReport{
		From: query.From.UTC(), To: query.To.UTC(), Generated: time.Now().UTC(),
		BucketSec: int64(attemptBucketMS / 1000), Models: []string{}, Accounts: []api.QuotaAccountUsage{}, Buckets: []api.QuotaBucket{},
		Records: []api.QuotaAttemptRecord{},
	}

	where := "bucket >= ? AND bucket < ?"
	args := []any{fromMS, toMS}
	if len(query.Accounts) > 0 {
		where += " AND account IN (" + placeholders(len(query.Accounts)) + ")"
		for _, v := range query.Accounts {
			args = append(args, v)
		}
	}
	if len(query.Models) > 0 {
		where += " AND model IN (" + placeholders(len(query.Models)) + ")"
		for _, v := range query.Models {
			args = append(args, v)
		}
	}

	type pairAgg struct {
		agg  api.QuotaModelUsage
		last int64
	}
	byPair := map[[2]string]*pairAgg{}
	modelSet := map[string]struct{}{}
	rows, err := store.db.QueryContext(ctx, `SELECT account, model, kind, SUM(attempts), SUM(input_tokens), SUM(output_tokens), SUM(total_tokens), MAX(last_time) FROM attempt_rollups WHERE `+where+` GROUP BY account, model, kind`, args...)
	if err != nil {
		return report, err
	}
	for rows.Next() {
		var account, model, kind string
		var count, inT, outT, totalT, last int64
		if err := rows.Scan(&account, &model, &kind, &count, &inT, &outT, &totalT, &last); err != nil {
			rows.Close()
			return report, err
		}
		key := [2]string{account, model}
		item := byPair[key]
		if item == nil {
			item = &pairAgg{agg: api.QuotaModelUsage{Model: model}}
			byPair[key] = item
		}
		item.agg.Attempts += count
		item.agg.InputTokens += inT
		item.agg.OutputTokens += outT
		item.agg.TotalTokens += totalT
		switch kind {
		case "ok":
			item.agg.Succeeded += count
		case "429":
			item.agg.Failed429 += count
		case "503":
			item.agg.Failed503 += count
		case "canceled":
			item.agg.Canceled += count
		default:
			item.agg.OtherFailed += count
		}
		if last > item.last {
			item.last = last
		}
		modelSet[model] = struct{}{}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return report, err
	}
	for model := range modelSet {
		report.Models = append(report.Models, model)
	}
	sort.Strings(report.Models)

	byAccount := map[string][]api.QuotaModelUsage{}
	for key, item := range byPair {
		if item.last > 0 {
			t := time.UnixMilli(item.last).UTC()
			item.agg.LastAt = &t
		}
		byAccount[key[0]] = append(byAccount[key[0]], item.agg)
	}
	for account, models := range byAccount {
		sort.Slice(models, func(i, j int) bool { return models[i].Model < models[j].Model })
		entry := api.QuotaAccountUsage{Account: account, ByModel: models, Totals: api.QuotaModelUsage{Attempts: 0}}
		for _, m := range models {
			entry.Totals.Attempts += m.Attempts
			entry.Totals.Succeeded += m.Succeeded
			entry.Totals.Failed429 += m.Failed429
			entry.Totals.Failed503 += m.Failed503
			entry.Totals.OtherFailed += m.OtherFailed
			entry.Totals.Canceled += m.Canceled
			entry.Totals.InputTokens += m.InputTokens
			entry.Totals.OutputTokens += m.OutputTokens
			entry.Totals.TotalTokens += m.TotalTokens
		}
		report.Accounts = append(report.Accounts, entry)
	}
	sort.Slice(report.Accounts, func(i, j int) bool { return report.Accounts[i].Account < report.Accounts[j].Account })

	bWhere := "bucket >= ? AND bucket < ?"
	bArgs := []any{fromMS, toMS}
	if len(query.Models) > 0 {
		bWhere += " AND model IN (" + placeholders(len(query.Models)) + ")"
		for _, v := range query.Models {
			bArgs = append(bArgs, v)
		}
	}
	buckets := map[int64]*api.QuotaBucket{}
	for at := (fromMS / attemptBucketMS) * attemptBucketMS; at < toMS; at += attemptBucketMS {
		buckets[at] = &api.QuotaBucket{At: time.UnixMilli(at).UTC()}
	}
	bRows, err := store.db.QueryContext(ctx, `SELECT bucket, kind, SUM(attempts) FROM attempt_rollups WHERE `+bWhere+` GROUP BY bucket, kind`, bArgs...)
	if err != nil {
		return report, err
	}
	for bRows.Next() {
		var at int64
		var kind string
		var count int64
		if err := bRows.Scan(&at, &kind, &count); err != nil {
			bRows.Close()
			return report, err
		}
		b := buckets[at]
		if b == nil {
			continue
		}
		b.Attempts += count
		if kind == "429" {
			b.Failed429 += count
		}
		if kind == "503" {
			b.Failed503 += count
		}
	}
	if err := errors.Join(bRows.Err(), bRows.Close()); err != nil {
		return report, err
	}
	keys := make([]int64, 0, len(buckets))
	for at := range buckets {
		keys = append(keys, at)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	for _, at := range keys {
		report.Buckets = append(report.Buckets, *buckets[at])
	}

	rWhere := "time >= ? AND time < ?"
	rArgs := []any{fromMS, toMS}
	if len(query.Accounts) > 0 {
		rWhere += " AND account IN (" + placeholders(len(query.Accounts)) + ")"
		for _, v := range query.Accounts {
			rArgs = append(rArgs, v)
		}
	}
	if len(query.Models) > 0 {
		rWhere += " AND model IN (" + placeholders(len(query.Models)) + ")"
		for _, v := range query.Models {
			rArgs = append(rArgs, v)
		}
	}
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM attempt_records WHERE `+rWhere, rArgs...).Scan(&report.TotalRecords); err != nil {
		return report, err
	}
	limit := query.PageSize
	if limit <= 0 {
		limit = 200
	}
	offset := (max(query.Page, 1) - 1) * limit
	rRows, err := store.db.QueryContext(ctx, `SELECT time, id, account, model, status, kind, error FROM attempt_records WHERE `+rWhere+` ORDER BY time DESC, id DESC, seq DESC LIMIT ? OFFSET ?`, append(append([]any{}, rArgs...), limit, offset)...)
	if err != nil {
		return report, err
	}
	for rRows.Next() {
		var at int64
		var rec api.QuotaAttemptRecord
		if err := rRows.Scan(&at, &rec.RequestID, &rec.Account, &rec.Model, &rec.Status, &rec.Kind, &rec.Error); err != nil {
			rRows.Close()
			return report, err
		}
		rec.Time = time.UnixMilli(at).UTC()
		report.Records = append(report.Records, rec)
	}
	return report, errors.Join(rRows.Err(), rRows.Close())
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// backfillAttemptsOnce 在首次升级启用尝试级账本时，把已有的 requests 记录回填进预聚合表
func (store *Store) backfillAttemptsOnce() error {
	var count int64
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM attempt_rollups`).Scan(&count); err != nil || count > 0 {
		return err
	}
	rows, err := store.db.Query(`SELECT id, time, model, account, channel, status, state, input_tokens, reasoning_tokens, reply_tokens, total_tokens, error, attempts FROM requests ORDER BY time`)
	if err != nil {
		return err
	}
	type item struct {
		row Row
	}
	var items []item
	for rows.Next() {
		var row Row
		var at int64
		var attempts string
		var duration int64
		if err := rows.Scan(&row.ID, &at, &row.Model, &row.Account, &row.Channel, &row.Status, &row.State,
			&row.InputTokens, &row.ReasoningTokens, &row.ReplyTokens, &row.TotalTokens, &row.Error, &attempts); err != nil {
			rows.Close()
			return err
		}
		_ = duration
		row.Time = time.UnixMilli(at).UTC()
		_ = json.Unmarshal([]byte(attempts), &row.Attempts)
		items = append(items, item{row: row})
	}
	if err := rows.Close(); err != nil {
		return err
	}
	tx, err := store.db.Begin()
	if err != nil {
		return err
	}
	for _, entry := range items {
		if err := writeAttemptRollups(tx, entry.row); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}
