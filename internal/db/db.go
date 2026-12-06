package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/modeldock/modeldock/internal/model"
)

type DB struct{ SQL *sql.DB }

func StorageRootID(path string) string {
	return fmt.Sprintf("root-%x", sha256.Sum256([]byte(path)))[:16]
}

func Open(path string) (*DB, error) {
	d, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	if _, err = d.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		d.Close()
		return nil, err
	}
	if err = migrate(d); err != nil {
		d.Close()
		return nil, err
	}
	return &DB{SQL: d}, nil
}

func migrate(d *sql.DB) error {
	_, err := d.Exec(`CREATE TABLE IF NOT EXISTS models (
		id TEXT PRIMARY KEY, name TEXT NOT NULL, parameters TEXT, quantization TEXT,
		source TEXT NOT NULL, format TEXT NOT NULL, task_json TEXT, license TEXT,
		files_json TEXT NOT NULL, runtimes_json TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
		local_path TEXT NOT NULL DEFAULT '', available INTEGER NOT NULL DEFAULT 0, size_bytes INTEGER NOT NULL DEFAULT 0, last_scanned TEXT NOT NULL DEFAULT '', managed INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE IF NOT EXISTS tasks (
		id TEXT PRIMARY KEY, model_id TEXT NOT NULL, status TEXT NOT NULL,
		bytes_total INTEGER NOT NULL DEFAULT 0, bytes_done INTEGER NOT NULL DEFAULT 0,
		current_file TEXT, error TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
		failure_kind TEXT NOT NULL DEFAULT '', speed_bps INTEGER NOT NULL DEFAULT 0, eta_seconds INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE IF NOT EXISTS download_task_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT, task_id TEXT NOT NULL, kind TEXT NOT NULL,
		message TEXT NOT NULL, created_at TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_download_task_events_task ON download_task_events(task_id,id);
	CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS generation_jobs (id TEXT PRIMARY KEY, status TEXT NOT NULL, payload TEXT NOT NULL, updated_at TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS video_batches (id TEXT PRIMARY KEY, status TEXT NOT NULL, payload TEXT NOT NULL, updated_at TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS monitor_samples (id INTEGER PRIMARY KEY AUTOINCREMENT, sampled_at TEXT NOT NULL, payload TEXT NOT NULL);
	CREATE INDEX IF NOT EXISTS idx_monitor_samples_time ON monitor_samples(sampled_at);
	CREATE TABLE IF NOT EXISTS storage_roots (id TEXT PRIMARY KEY, path TEXT UNIQUE NOT NULL, name TEXT NOT NULL, is_default INTEGER NOT NULL DEFAULT 0, available INTEGER NOT NULL DEFAULT 0, last_scanned TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL);`)
	if err != nil {
		return err
	}
	_, err = d.Exec(`CREATE TABLE IF NOT EXISTS model_conversions (
		id TEXT PRIMARY KEY, model_id TEXT NOT NULL, status TEXT NOT NULL, target TEXT NOT NULL,
		quantization TEXT NOT NULL DEFAULT '', output_model_id TEXT NOT NULL DEFAULT '',
		output_path TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL, updated_at TEXT NOT NULL
	); CREATE INDEX IF NOT EXISTS idx_model_conversions_model ON model_conversions(model_id, updated_at)`)
	if err != nil {
		return err
	}
	_, err = d.Exec(`CREATE TABLE IF NOT EXISTS llama_token_samples (id INTEGER PRIMARY KEY AUTOINCREMENT, sampled_at TEXT NOT NULL, prompt_tokens INTEGER NOT NULL DEFAULT 0, cached_tokens INTEGER NOT NULL DEFAULT 0, predicted_tokens INTEGER NOT NULL DEFAULT 0, generation_seconds REAL NOT NULL DEFAULT 0, processing_requests INTEGER NOT NULL DEFAULT 0); CREATE INDEX IF NOT EXISTS idx_llama_token_samples_time ON llama_token_samples(sampled_at); CREATE TABLE IF NOT EXISTS llama_token_totals (id INTEGER PRIMARY KEY CHECK(id=1), prompt_tokens INTEGER NOT NULL DEFAULT 0, cached_tokens INTEGER NOT NULL DEFAULT 0, predicted_tokens INTEGER NOT NULL DEFAULT 0, generation_seconds REAL NOT NULL DEFAULT 0, today TEXT NOT NULL DEFAULT '', today_prompt_tokens INTEGER NOT NULL DEFAULT 0, today_cached_tokens INTEGER NOT NULL DEFAULT 0, today_predicted_tokens INTEGER NOT NULL DEFAULT 0, last_prompt_tokens INTEGER NOT NULL DEFAULT 0, last_cached_tokens INTEGER NOT NULL DEFAULT 0, last_predicted_tokens INTEGER NOT NULL DEFAULT 0, last_generation_seconds REAL NOT NULL DEFAULT 0, processing_requests INTEGER NOT NULL DEFAULT 0)`)
	if err != nil {
		return err
	}
	_, _ = d.Exec(`INSERT OR IGNORE INTO llama_token_totals(id,prompt_tokens,cached_tokens,predicted_tokens,generation_seconds,processing_requests,last_prompt_tokens,last_cached_tokens,last_predicted_tokens,last_generation_seconds) SELECT 1,COALESCE(MAX(prompt_tokens),0),COALESCE(MAX(cached_tokens),0),COALESCE(MAX(predicted_tokens),0),COALESCE(MAX(generation_seconds),0),COALESCE(MAX(processing_requests),0),COALESCE(MAX(prompt_tokens),0),COALESCE(MAX(cached_tokens),0),COALESCE(MAX(predicted_tokens),0),COALESCE(MAX(generation_seconds),0) FROM llama_token_samples`)
	for _, q := range []string{`ALTER TABLE models ADD COLUMN local_path TEXT NOT NULL DEFAULT ''`, `ALTER TABLE models ADD COLUMN available INTEGER NOT NULL DEFAULT 0`, `ALTER TABLE models ADD COLUMN size_bytes INTEGER NOT NULL DEFAULT 0`, `ALTER TABLE models ADD COLUMN last_scanned TEXT NOT NULL DEFAULT ''`, `ALTER TABLE models ADD COLUMN managed INTEGER NOT NULL DEFAULT 0`} {
		_, _ = d.Exec(q)
	}
	for _, q := range []string{`ALTER TABLE tasks ADD COLUMN failure_kind TEXT NOT NULL DEFAULT ''`, `ALTER TABLE tasks ADD COLUMN speed_bps INTEGER NOT NULL DEFAULT 0`, `ALTER TABLE tasks ADD COLUMN eta_seconds INTEGER NOT NULL DEFAULT 0`} {
		_, _ = d.Exec(q)
	}
	_, _ = d.Exec(`ALTER TABLE models ADD COLUMN alias TEXT NOT NULL DEFAULT ''`)
	_, err = d.Exec(`CREATE TABLE IF NOT EXISTS api_call_logs (
		id INTEGER PRIMARY KEY AUTOINCREMENT, endpoint TEXT NOT NULL, model TEXT NOT NULL DEFAULT '', status INTEGER NOT NULL DEFAULT 200,
		latency_ms INTEGER NOT NULL DEFAULT 0, input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0,
		error TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL
	)`)
	if err != nil {
		return err
	}
	for _, q := range []string{`ALTER TABLE api_call_logs ADD COLUMN total_tokens INTEGER NOT NULL DEFAULT 0`, `ALTER TABLE api_call_logs ADD COLUMN tokens_per_second REAL NOT NULL DEFAULT 0`} {
		_, _ = d.Exec(q)
	}
	_, _ = d.Exec(`UPDATE api_call_logs SET total_tokens=input_tokens+output_tokens, tokens_per_second=CASE WHEN latency_ms>0 THEN output_tokens*1000.0/latency_ms ELSE 0 END WHERE total_tokens=0`)
	return nil
}

func (d *DB) SaveMonitorSample(ctx context.Context, sampledAt time.Time, payload string) error {
	_, err := d.SQL.ExecContext(ctx, `INSERT INTO monitor_samples(sampled_at,payload) VALUES(?,?)`, sampledAt.UTC().Format(time.RFC3339Nano), payload)
	return err
}

func (d *DB) MonitorSamples(ctx context.Context, since time.Time, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 4320
	}
	rows, err := d.SQL.QueryContext(ctx, `SELECT payload FROM monitor_samples WHERE sampled_at >= ? ORDER BY sampled_at ASC LIMIT ?`, since.UTC().Format(time.RFC3339Nano), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]string, 0)
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		result = append(result, payload)
	}
	return result, rows.Err()
}

func (d *DB) DeleteMonitorSamples(ctx context.Context, before *time.Time) error {
	if before == nil {
		_, err := d.SQL.ExecContext(ctx, `DELETE FROM monitor_samples`)
		return err
	}
	_, err := d.SQL.ExecContext(ctx, `DELETE FROM monitor_samples WHERE sampled_at < ?`, before.UTC().Format(time.RFC3339Nano))
	return err
}

func (d *DB) SaveConversion(ctx context.Context, job model.ConversionJob) error {
	if job.CreatedAt.IsZero() {
		job.CreatedAt = time.Now().UTC()
	}
	job.UpdatedAt = time.Now().UTC()
	_, err := d.SQL.ExecContext(ctx, `INSERT INTO model_conversions(id,model_id,status,target,quantization,output_model_id,output_path,error,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET status=excluded.status,quantization=excluded.quantization,output_model_id=excluded.output_model_id,output_path=excluded.output_path,error=excluded.error,updated_at=excluded.updated_at`,
		job.ID, job.ModelID, job.Status, job.Target, job.Quantization, job.OutputModelID, job.OutputPath, job.Error, job.CreatedAt.Format(time.RFC3339Nano), job.UpdatedAt.Format(time.RFC3339Nano))
	return err
}

func (d *DB) Conversion(ctx context.Context, id string) (model.ConversionJob, error) {
	var job model.ConversionJob
	var created, updated string
	err := d.SQL.QueryRowContext(ctx, `SELECT id,model_id,status,target,quantization,output_model_id,output_path,error,created_at,updated_at FROM model_conversions WHERE id=?`, id).
		Scan(&job.ID, &job.ModelID, &job.Status, &job.Target, &job.Quantization, &job.OutputModelID, &job.OutputPath, &job.Error, &created, &updated)
	if err != nil {
		return job, err
	}
	job.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	job.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	return job, nil
}

func (d *DB) Conversions(ctx context.Context, modelID string) ([]model.ConversionJob, error) {
	query := `SELECT id,model_id,status,target,quantization,output_model_id,output_path,error,created_at,updated_at FROM model_conversions ORDER BY updated_at DESC`
	args := []any{}
	if modelID != "" {
		query = `SELECT id,model_id,status,target,quantization,output_model_id,output_path,error,created_at,updated_at FROM model_conversions WHERE model_id=? ORDER BY updated_at DESC`
		args = append(args, modelID)
	}
	rows, err := d.SQL.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := make([]model.ConversionJob, 0)
	for rows.Next() {
		var job model.ConversionJob
		var created, updated string
		if err = rows.Scan(&job.ID, &job.ModelID, &job.Status, &job.Target, &job.Quantization, &job.OutputModelID, &job.OutputPath, &job.Error, &created, &updated); err != nil {
			return nil, err
		}
		job.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		job.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

type LlamaTokenSample struct {
	SampledAt          time.Time `json:"sampledAt"`
	PromptTokens       int64     `json:"promptTokens"`
	CachedTokens       int64     `json:"cachedTokens"`
	PredictedTokens    int64     `json:"predictedTokens"`
	GenerationSeconds  float64   `json:"generationSeconds"`
	ProcessingRequests int64     `json:"processingRequests"`
}

func (d *DB) AddLlamaTokenSample(ctx context.Context, sample LlamaTokenSample) error {
	tx, err := d.SQL.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO llama_token_samples(sampled_at,prompt_tokens,cached_tokens,predicted_tokens,generation_seconds,processing_requests) VALUES(?,?,?,?,?,?)`, sample.SampledAt.UTC().Format(time.RFC3339Nano), sample.PromptTokens, sample.CachedTokens, sample.PredictedTokens, sample.GenerationSeconds, sample.ProcessingRequests); err != nil {
		return err
	}
	var lp, lc, lo int64
	var ls float64
	_ = tx.QueryRowContext(ctx, `SELECT last_prompt_tokens,last_cached_tokens,last_predicted_tokens,last_generation_seconds FROM llama_token_totals WHERE id=1`).Scan(&lp, &lc, &lo, &ls)
	dp, dc, do, ds := sample.PromptTokens-lp, sample.CachedTokens-lc, sample.PredictedTokens-lo, sample.GenerationSeconds-ls
	if dp < 0 {
		dp = sample.PromptTokens
	}
	if dc < 0 {
		dc = sample.CachedTokens
	}
	if do < 0 {
		do = sample.PredictedTokens
	}
	if ds < 0 {
		ds = sample.GenerationSeconds
	}
	day := sample.SampledAt.UTC().Format("2006-01-02")
	_, err = tx.ExecContext(ctx, `INSERT INTO llama_token_totals(id,prompt_tokens,cached_tokens,predicted_tokens,generation_seconds,today,today_prompt_tokens,today_cached_tokens,today_predicted_tokens,last_prompt_tokens,last_cached_tokens,last_predicted_tokens,last_generation_seconds,processing_requests) VALUES(1,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET prompt_tokens=llama_token_totals.prompt_tokens+excluded.prompt_tokens,cached_tokens=llama_token_totals.cached_tokens+excluded.cached_tokens,predicted_tokens=llama_token_totals.predicted_tokens+excluded.predicted_tokens,generation_seconds=llama_token_totals.generation_seconds+excluded.generation_seconds,today=excluded.today,today_prompt_tokens=CASE WHEN llama_token_totals.today=excluded.today THEN llama_token_totals.today_prompt_tokens+excluded.today_prompt_tokens ELSE excluded.today_prompt_tokens END,today_cached_tokens=CASE WHEN llama_token_totals.today=excluded.today THEN llama_token_totals.today_cached_tokens+excluded.today_cached_tokens ELSE excluded.today_cached_tokens END,today_predicted_tokens=CASE WHEN llama_token_totals.today=excluded.today THEN llama_token_totals.today_predicted_tokens+excluded.today_predicted_tokens ELSE excluded.today_predicted_tokens END,last_prompt_tokens=excluded.last_prompt_tokens,last_cached_tokens=excluded.last_cached_tokens,last_predicted_tokens=excluded.last_predicted_tokens,last_generation_seconds=excluded.last_generation_seconds,processing_requests=excluded.processing_requests`, dp, dc, do, ds, day, dp, dc, do, sample.PromptTokens, sample.CachedTokens, sample.PredictedTokens, sample.GenerationSeconds, sample.ProcessingRequests)
	if err != nil {
		return err
	}
	return tx.Commit()
}
func (d *DB) LlamaTokenSummary(ctx context.Context) (map[string]any, error) {
	var prompt, cached, predicted int64
	var seconds float64
	var processing int64
	var todayPrompt, todayCached, todayPredicted int64
	var day string
	err := d.SQL.QueryRowContext(ctx, `SELECT prompt_tokens,cached_tokens,predicted_tokens,generation_seconds,processing_requests,today,today_prompt_tokens,today_cached_tokens,today_predicted_tokens FROM llama_token_totals WHERE id=1`).Scan(&prompt, &cached, &predicted, &seconds, &processing, &day, &todayPrompt, &todayCached, &todayPredicted)
	if err != nil {
		if err == sql.ErrNoRows {
			return map[string]any{"promptTokens": 0, "cachedTokens": 0, "predictedTokens": 0, "generationSeconds": 0, "processingRequests": 0, "todayPromptTokens": 0, "todayCachedTokens": 0, "todayPredictedTokens": 0}, nil
		}
		return nil, err
	}
	if day != time.Now().UTC().Format("2006-01-02") {
		todayPrompt, todayCached, todayPredicted = 0, 0, 0
	}
	return map[string]any{"promptTokens": prompt, "cachedTokens": cached, "predictedTokens": predicted, "generationSeconds": seconds, "processingRequests": processing, "todayPromptTokens": todayPrompt, "todayCachedTokens": todayCached, "todayPredictedTokens": todayPredicted, "sampledAt": time.Now().UTC()}, nil
}

type APICallLog struct {
	ID              int64     `json:"id"`
	Endpoint        string    `json:"endpoint"`
	Model           string    `json:"model"`
	Status          int       `json:"status"`
	LatencyMS       int64     `json:"latencyMs"`
	InputTokens     int       `json:"inputTokens"`
	OutputTokens    int       `json:"outputTokens"`
	TotalTokens     int       `json:"totalTokens"`
	TokensPerSecond float64   `json:"tokensPerSecond"`
	Error           string    `json:"error,omitempty"`
	CreatedAt       time.Time `json:"createdAt"`
}

func (d *DB) AddAPICallLog(ctx context.Context, log APICallLog) error {
	log.TotalTokens = log.InputTokens + log.OutputTokens
	if log.LatencyMS > 0 {
		log.TokensPerSecond = float64(log.OutputTokens) * 1000 / float64(log.LatencyMS)
	}
	_, err := d.SQL.ExecContext(ctx, `INSERT INTO api_call_logs(endpoint,model,status,latency_ms,input_tokens,output_tokens,total_tokens,tokens_per_second,error,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, log.Endpoint, log.Model, log.Status, log.LatencyMS, log.InputTokens, log.OutputTokens, log.TotalTokens, log.TokensPerSecond, log.Error, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (d *DB) APICallLogs(ctx context.Context, limit int) ([]APICallLog, error) {
	if limit < 1 || limit > 500 {
		limit = 100
	}
	rows, err := d.SQL.QueryContext(ctx, `SELECT id,endpoint,model,status,latency_ms,input_tokens,output_tokens,total_tokens,tokens_per_second,error,created_at FROM api_call_logs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]APICallLog, 0)
	for rows.Next() {
		var item APICallLog
		var created string
		if err = rows.Scan(&item.ID, &item.Endpoint, &item.Model, &item.Status, &item.LatencyMS, &item.InputTokens, &item.OutputTokens, &item.TotalTokens, &item.TokensPerSecond, &item.Error, &created); err != nil {
			return nil, err
		}
		item.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, item)
	}
	return out, rows.Err()
}

type APICallDay struct {
	Date         string `json:"date"`
	Calls        int64  `json:"calls"`
	InputTokens  int64  `json:"inputTokens"`
	OutputTokens int64  `json:"outputTokens"`
	TotalTokens  int64  `json:"totalTokens"`
}

func (d *DB) APICallSummary(ctx context.Context) (map[string]any, error) {
	today := time.Now().UTC().Format("2006-01-02")
	var totalCalls, todayCalls, totalTokens, todayTokens int64
	var averageLatency, todayAverageLatency float64
	err := d.SQL.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(total_tokens),0), COALESCE(AVG(latency_ms),0), COALESCE(SUM(CASE WHEN substr(created_at,1,10)=? THEN 1 ELSE 0 END),0), COALESCE(SUM(CASE WHEN substr(created_at,1,10)=? THEN total_tokens ELSE 0 END),0), COALESCE(AVG(CASE WHEN substr(created_at,1,10)=? THEN latency_ms END),0) FROM api_call_logs`, today, today, today).Scan(&totalCalls, &totalTokens, &averageLatency, &todayCalls, &todayTokens, &todayAverageLatency)
	if err != nil {
		return nil, err
	}
	start := time.Now().UTC().AddDate(0, 0, -6).Format("2006-01-02")
	rows, err := d.SQL.QueryContext(ctx, `SELECT substr(created_at,1,10), COUNT(*), COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0), COALESCE(SUM(total_tokens),0) FROM api_call_logs WHERE substr(created_at,1,10)>=? GROUP BY substr(created_at,1,10) ORDER BY substr(created_at,1,10)`, start)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byDate := map[string]APICallDay{}
	for rows.Next() {
		var day APICallDay
		if err := rows.Scan(&day.Date, &day.Calls, &day.InputTokens, &day.OutputTokens, &day.TotalTokens); err != nil {
			return nil, err
		}
		byDate[day.Date] = day
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	days := make([]APICallDay, 0, 7)
	base := time.Now().UTC().AddDate(0, 0, -6)
	for index := 0; index < 7; index++ {
		date := base.AddDate(0, 0, index).Format("2006-01-02")
		day := byDate[date]
		day.Date = date
		days = append(days, day)
	}
	return map[string]any{"totalCalls": totalCalls, "todayCalls": todayCalls, "totalTokens": totalTokens, "todayTokens": todayTokens, "averageLatencyMs": averageLatency, "todayAverageLatencyMs": todayAverageLatency, "days": days}, nil
}

type VideoBatchRecord struct{ ID, Status, Payload string }

func (d *DB) SaveVideoBatch(ctx context.Context, id, status, payload string) error {
	_, err := d.SQL.ExecContext(ctx, `INSERT INTO video_batches(id,status,payload,updated_at) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET status=excluded.status,payload=excluded.payload,updated_at=excluded.updated_at`, id, status, payload, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (d *DB) VideoBatches(ctx context.Context) ([]VideoBatchRecord, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT id,status,payload FROM video_batches ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var batches []VideoBatchRecord
	for rows.Next() {
		var batch VideoBatchRecord
		if err := rows.Scan(&batch.ID, &batch.Status, &batch.Payload); err != nil {
			return nil, err
		}
		batches = append(batches, batch)
	}
	return batches, rows.Err()
}

func (d *DB) DeleteVideoBatch(ctx context.Context, id string) error {
	_, err := d.SQL.ExecContext(ctx, `DELETE FROM video_batches WHERE id=?`, id)
	return err
}

type GenerationJobRecord struct {
	ID      string
	Status  string
	Payload string
}

func (d *DB) SaveGenerationJob(ctx context.Context, id, status, payload string) error {
	_, err := d.SQL.ExecContext(ctx, `INSERT INTO generation_jobs(id,status,payload,updated_at) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET status=excluded.status,payload=excluded.payload,updated_at=excluded.updated_at`, id, status, payload, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (d *DB) GenerationJobs(ctx context.Context) ([]GenerationJobRecord, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT id,status,payload FROM generation_jobs ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []GenerationJobRecord
	for rows.Next() {
		var job GenerationJobRecord
		if err := rows.Scan(&job.ID, &job.Status, &job.Payload); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (d *DB) Setting(ctx context.Context, key, fallback string) string {
	var v string
	if d.SQL.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, key).Scan(&v) != nil {
		return fallback
	}
	return v
}
func (d *DB) SetSetting(ctx context.Context, key, value string) error {
	_, e := d.SQL.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return e
}

type StorageRoot struct {
	ID          string    `json:"id"`
	Path        string    `json:"path"`
	Name        string    `json:"name"`
	Default     bool      `json:"default"`
	Available   bool      `json:"available"`
	LastScanned time.Time `json:"lastScanned,omitempty"`
}

func (d *DB) StorageRoots(ctx context.Context) ([]StorageRoot, error) {
	rows, e := d.SQL.QueryContext(ctx, `SELECT id,path,name,is_default,available,last_scanned FROM storage_roots ORDER BY is_default DESC,name`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []StorageRoot
	for rows.Next() {
		var r StorageRoot
		var def, av int
		var last string
		if e = rows.Scan(&r.ID, &r.Path, &r.Name, &def, &av, &last); e != nil {
			return nil, e
		}
		r.Default = def != 0
		r.Available = av != 0
		if last != "" {
			r.LastScanned, _ = time.Parse(time.RFC3339Nano, last)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
func (d *DB) SaveStorageRoot(ctx context.Context, r StorageRoot) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, e := d.SQL.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if r.Default {
		if _, e = tx.ExecContext(ctx, `UPDATE storage_roots SET is_default=0`); e != nil {
			return e
		}
	}
	var existing string
	e = tx.QueryRowContext(ctx, `SELECT id FROM storage_roots WHERE path=?`, r.Path).Scan(&existing)
	if e == nil {
		_, e = tx.ExecContext(ctx, `UPDATE storage_roots SET name=?,is_default=?,available=?,last_scanned=? WHERE id=?`, r.Name, r.Default, r.Available, r.LastScanned.Format(time.RFC3339Nano), existing)
	} else if e == sql.ErrNoRows {
		_, e = tx.ExecContext(ctx, `INSERT INTO storage_roots(id,path,name,is_default,available,last_scanned,created_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET path=excluded.path,name=excluded.name,is_default=excluded.is_default,available=excluded.available,last_scanned=excluded.last_scanned`, r.ID, r.Path, r.Name, r.Default, r.Available, r.LastScanned.Format(time.RFC3339Nano), now)
	}
	if e != nil {
		return e
	}
	return tx.Commit()
}
func (d *DB) DeleteStorageRoot(ctx context.Context, id string) error {
	_, e := d.SQL.ExecContext(ctx, `DELETE FROM storage_roots WHERE id=?`, id)
	return e
}

func (d *DB) ModelCountUnderRoot(ctx context.Context, root string) (int, error) {
	var n int
	prefix := strings.TrimRight(root, `/\\`) + string(filepath.Separator)
	err := d.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM models WHERE substr(local_path,1,length(?))=?`, prefix, prefix).Scan(&n)
	return n, err
}

func (d *DB) RelocateModels(ctx context.Context, from, to string) error {
	from, err := filepath.Abs(from)
	if err != nil {
		return err
	}
	to, err = filepath.Abs(to)
	if err != nil {
		return err
	}
	fromPrefix := strings.TrimRight(from, string(filepath.Separator)) + string(filepath.Separator)
	rows, err := d.SQL.QueryContext(ctx, `SELECT id,local_path,files_json FROM models WHERE local_path<>''`)
	if err != nil {
		return err
	}
	type change struct {
		id, path string
		files    []model.File
	}
	changes := []change{}
	for rows.Next() {
		var id, p, raw string
		if err = rows.Scan(&id, &p, &raw); err != nil {
			rows.Close()
			return err
		}
		if p != from && !strings.HasPrefix(p, fromPrefix) {
			continue
		}
		rel, e := filepath.Rel(from, p)
		if e != nil {
			rows.Close()
			return e
		}
		var files []model.File
		if e = json.Unmarshal([]byte(raw), &files); e != nil {
			rows.Close()
			return e
		}
		for i := range files {
			if filepath.IsAbs(files[i].Path) && (files[i].Path == from || strings.HasPrefix(files[i].Path, fromPrefix)) {
				fRel, e := filepath.Rel(from, files[i].Path)
				if e != nil {
					rows.Close()
					return e
				}
				files[i].Path = filepath.Join(to, fRel)
			} else if !filepath.IsAbs(files[i].Path) {
				files[i].Path = filepath.Join(to, rel, files[i].Path)
			}
		}
		changes = append(changes, change{id: id, path: filepath.Join(to, rel), files: files})
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	tx, err := d.SQL.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, c := range changes {
		raw, e := json.Marshal(c.files)
		if e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `UPDATE models SET local_path=?,files_json=?,updated_at=? WHERE id=?`, c.path, string(raw), time.Now().UTC().Format(time.RFC3339Nano), c.id); e != nil {
			return e
		}
	}
	return tx.Commit()
}

func (d *DB) Close() error { return d.SQL.Close() }

func (d *DB) SaveModel(ctx context.Context, m model.Manifest) error {
	if m.Source == "ollama" {
		// Ollama owns the model files; availability is determined by the Ollama API.
		m.Available = true
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now().UTC()
	}
	m.UpdatedAt = time.Now().UTC()
	tasks, _ := json.Marshal(m.Task)
	files, _ := json.Marshal(m.Files)
	runtimes, _ := json.Marshal(m.Runtimes)
	_, err := d.SQL.ExecContext(ctx, `INSERT INTO models(id,name,alias,parameters,quantization,source,format,task_json,license,files_json,runtimes_json,created_at,updated_at,local_path,available,size_bytes,last_scanned,managed)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,alias=CASE WHEN excluded.alias<>'' THEN excluded.alias ELSE models.alias END,parameters=excluded.parameters,quantization=excluded.quantization,source=excluded.source,format=excluded.format,task_json=excluded.task_json,license=excluded.license,files_json=excluded.files_json,runtimes_json=excluded.runtimes_json,updated_at=excluded.updated_at,local_path=excluded.local_path,available=excluded.available,size_bytes=excluded.size_bytes,last_scanned=excluded.last_scanned,managed=excluded.managed`,
		m.ID, m.Name, m.Alias, m.Parameters, m.Quant, m.Source, m.Format, string(tasks), m.License, string(files), string(runtimes), m.CreatedAt.Format(time.RFC3339Nano), m.UpdatedAt.Format(time.RFC3339Nano), m.LocalPath, m.Available, m.SizeBytes, m.LastScanned.Format(time.RFC3339Nano), m.Managed)
	return err
}

func scanModel(row interface{ Scan(...any) error }) (model.Manifest, error) {
	var m model.Manifest
	var tasks, files, runtimes, created, updated, lastScanned string
	err := row.Scan(&m.ID, &m.Name, &m.Alias, &m.Parameters, &m.Quant, &m.Source, &m.Format, &tasks, &m.License, &files, &runtimes, &created, &updated, &m.LocalPath, &m.Available, &m.SizeBytes, &lastScanned, &m.Managed)
	if err != nil {
		return m, err
	}
	if m.Source == "ollama" {
		m.Available = true
	}
	if err = json.Unmarshal([]byte(tasks), &m.Task); err != nil {
		return m, err
	}
	if err = json.Unmarshal([]byte(files), &m.Files); err != nil {
		return m, err
	}
	if runtimes != "" {
		_ = json.Unmarshal([]byte(runtimes), &m.Runtimes)
	}
	m.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	m.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	if lastScanned != "" {
		m.LastScanned, _ = time.Parse(time.RFC3339Nano, lastScanned)
	}
	return m, nil
}

func (d *DB) Models(ctx context.Context) ([]model.Manifest, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT id,name,alias,parameters,quantization,source,format,task_json,license,files_json,runtimes_json,created_at,updated_at,local_path,available,size_bytes,last_scanned,managed FROM models ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Manifest, 0)
	for rows.Next() {
		m, e := scanModel(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
func (d *DB) Model(ctx context.Context, id string) (model.Manifest, error) {
	return scanModel(d.SQL.QueryRowContext(ctx, `SELECT id,name,alias,parameters,quantization,source,format,task_json,license,files_json,runtimes_json,created_at,updated_at,local_path,available,size_bytes,last_scanned,managed FROM models WHERE id=?`, id))
}
func (d *DB) DeleteModel(ctx context.Context, id string) error {
	r, err := d.SQL.ExecContext(ctx, `DELETE FROM models WHERE id=?`, id)
	if err == nil {
		n, _ := r.RowsAffected()
		if n == 0 {
			return fmt.Errorf("model %q not found", id)
		}
	}
	return err
}

func (d *DB) SetModelManaged(ctx context.Context, id string, managed bool) error {
	res, err := d.SQL.ExecContext(ctx, `UPDATE models SET managed=?,updated_at=? WHERE id=?`, managed, time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("model %q not found", id)
	}
	return nil
}

func (d *DB) SetModelAlias(ctx context.Context, id, alias string) error {
	_, err := d.SQL.ExecContext(ctx, `UPDATE models SET alias=?,updated_at=? WHERE id=?`, strings.TrimSpace(alias), time.Now().UTC().Format(time.RFC3339Nano), id)
	return err
}

// MarkRootModelsUnavailable keeps the historical index while reflecting files
// that disappeared from a scanned storage root.
func (d *DB) MarkRootModelsUnavailable(ctx context.Context, root string, seen []string) error {
	if len(seen) == 0 {
		_, err := d.SQL.ExecContext(ctx, `UPDATE models SET available=0,updated_at=? WHERE source='local' AND local_path LIKE ?`, time.Now().UTC().Format(time.RFC3339Nano), root+"%")
		return err
	}
	q := `UPDATE models SET available=0,updated_at=? WHERE source='local' AND local_path LIKE ? AND local_path NOT IN (` + strings.Repeat("?,", len(seen)-1) + `?)`
	args := []any{time.Now().UTC().Format(time.RFC3339Nano), root + "%"}
	for _, path := range seen {
		args = append(args, path)
	}
	_, err := d.SQL.ExecContext(ctx, q, args...)
	return err
}
func (d *DB) SaveTask(ctx context.Context, t model.Task) error {
	_, err := d.SQL.ExecContext(ctx, `INSERT INTO tasks(id,model_id,status,bytes_total,bytes_done,current_file,error,created_at,updated_at,failure_kind,speed_bps,eta_seconds) VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET status=excluded.status,bytes_total=excluded.bytes_total,bytes_done=excluded.bytes_done,current_file=excluded.current_file,error=excluded.error,updated_at=excluded.updated_at,failure_kind=excluded.failure_kind,speed_bps=excluded.speed_bps,eta_seconds=excluded.eta_seconds`, t.ID, t.ModelID, t.Status, t.BytesTotal, t.BytesDone, t.CurrentFile, t.Error, t.CreatedAt.Format(time.RFC3339Nano), t.UpdatedAt.Format(time.RFC3339Nano), t.FailureKind, t.SpeedBPS, t.ETASeconds)
	return err
}

type TaskEvent struct {
	ID        int64     `json:"id"`
	TaskID    string    `json:"taskId"`
	Kind      string    `json:"kind"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"createdAt"`
}

func (d *DB) AddTaskEvent(ctx context.Context, taskID, kind, message string) error {
	_, err := d.SQL.ExecContext(ctx, `INSERT INTO download_task_events(task_id,kind,message,created_at) VALUES(?,?,?,?)`, taskID, kind, message, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (d *DB) TaskEvents(ctx context.Context, taskID string) ([]TaskEvent, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT id,task_id,kind,message,created_at FROM download_task_events WHERE task_id=? ORDER BY id DESC LIMIT 200`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TaskEvent, 0)
	for rows.Next() {
		var event TaskEvent
		var created string
		if err = rows.Scan(&event.ID, &event.TaskID, &event.Kind, &event.Message, &created); err != nil {
			return nil, err
		}
		event.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, event)
	}
	return out, rows.Err()
}

func (d *DB) DeleteTaskEvents(ctx context.Context, taskID string) error {
	_, err := d.SQL.ExecContext(ctx, `DELETE FROM download_task_events WHERE task_id=?`, taskID)
	return err
}

func (d *DB) Tasks(ctx context.Context) ([]model.Task, error) {
	rows, e := d.SQL.QueryContext(ctx, `SELECT id,model_id,status,bytes_total,bytes_done,current_file,error,created_at,updated_at,failure_kind,speed_bps,eta_seconds FROM tasks ORDER BY updated_at DESC`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := make([]model.Task, 0)
	for rows.Next() {
		var t model.Task
		var c, u string
		if e = rows.Scan(&t.ID, &t.ModelID, &t.Status, &t.BytesTotal, &t.BytesDone, &t.CurrentFile, &t.Error, &c, &u, &t.FailureKind, &t.SpeedBPS, &t.ETASeconds); e != nil {
			return nil, e
		}
		t.CreatedAt, _ = time.Parse(time.RFC3339Nano, c)
		t.UpdatedAt, _ = time.Parse(time.RFC3339Nano, u)
		out = append(out, t)
	}
	return out, rows.Err()
}

func (d *DB) UpdateTaskStatus(ctx context.Context, id, status string) error {
	res, err := d.SQL.ExecContext(ctx, `UPDATE tasks SET status=?, updated_at=? WHERE id=?`, status, time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("task %q not found", id)
	}
	return nil
}

func (d *DB) Task(ctx context.Context, id string) (model.Task, error) {
	var t model.Task
	var c, u string
	err := d.SQL.QueryRowContext(ctx, `SELECT id,model_id,status,bytes_total,bytes_done,current_file,error,created_at,updated_at,failure_kind,speed_bps,eta_seconds FROM tasks WHERE id=?`, id).Scan(&t.ID, &t.ModelID, &t.Status, &t.BytesTotal, &t.BytesDone, &t.CurrentFile, &t.Error, &c, &u, &t.FailureKind, &t.SpeedBPS, &t.ETASeconds)
	if err != nil {
		return t, err
	}
	t.CreatedAt, _ = time.Parse(time.RFC3339Nano, c)
	t.UpdatedAt, _ = time.Parse(time.RFC3339Nano, u)
	return t, nil
}

func (d *DB) DeleteTask(ctx context.Context, id string) error {
	if err := d.DeleteTaskEvents(ctx, id); err != nil {
		return err
	}
	result, err := d.SQL.ExecContext(ctx, `DELETE FROM tasks WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return fmt.Errorf("task %q not found", id)
	}
	return nil
}
