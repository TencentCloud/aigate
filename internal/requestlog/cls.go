//
//
// Tencent is pleased to support the open source community by making Tencent Cloud AIGate available.
//
// Copyright (C) 2026 Tencent.
// All rights reserved.
//
// If you have downloaded a copy of the Tencent Cloud AIGate source code from Tencent,
// please note that Tencent Cloud AIGate source code is licensed under the Apache 2.0 License,
// A copy of the Apache 2.0 License is included in this file.
//
//

package requestlog

// 本文件实现基于腾讯云日志服务（CLS）的请求日志插件。它通过云 API 通用 SDK
// （tencentcloud-sdk-go）调用 DescribeIndex / ModifyIndex / SearchLog / UploadLog，
// 不依赖 protoc 工具链：UploadLog 的 LogGroupList 由 cls_pb.go 手写编码。
//
// 与 sqlite / es 的差异（见 docs/request-log.zh-CN.md）：
//   - 保留期由 CLS 日志主题的生命周期配置负责，Retention() 恒为 0，Prune 是空操作；
//   - SearchLog 必须给时间范围，缺省时取最近 7 天；
//   - 一次 Search 发两次调用（结果 + count(*)）才能拿到 total，count 失败降级为 0。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	cls "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cls/v20201016"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	tcerr "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
)

const (
	// defaultCLSTimeout 是未配置 timeout 时的 SDK 请求超时。
	defaultCLSTimeout = "10s"
	// defaultCLSWindow 是 Search/Get 未给时间范围时查询的最近窗口。
	defaultCLSWindow = 7 * 24 * time.Hour
	// clsQuerySyntaxCQL 是 SearchLog 的检索语法取值：1 表示 CQL（CLS 专用语法）。
	clsQuerySyntaxCQL = 1
	// clsMaxPageSize 是允许的 page_size 上限。CLS 的 Limit 可到 1000，但反序列化后的
	// 每条记录都携带完整正文（CLS 无法像 es 的 _source 那样在服务端裁剪字段），
	// 因此这里收紧到与 queryparams.MaxPageSize 一致，避免一次列表请求占用过多内存。
	clsMaxPageSize = 500
	// clsMaxQueryBytes 是 SearchLog QueryString 的长度上限（服务端限制 12KB）。
	clsMaxQueryBytes = 12 * 1024
	// clsMaxValueBytes 是单个 LogGroup 全部 value 之和的服务端上限（5MB）。
	clsMaxValueBytes = 5 * 1024 * 1024
	// clsDefaultPageSize 与 queryparams.DefaultPageSize 一致，供零值 Query 兜底。
	clsDefaultPageSize = 50
	// clsCountColumn 是 count 查询结果里统计列的名字。
	clsCountColumn = "cnt"
)

var (
	errCLSClosed         = errors.New("request log cls plugin is closed")
	errCLSNotInitialized = errors.New("request log cls plugin is not initialized")

	// clsEndpoint 是 CLS 云 API 域名；测试把它指向进程内 mock，生产用官方域名。
	clsEndpoint = "cls.tencentcloudapi.com"
)

// clsConfig 是插件私有配置：必填 region/topic_id/secret_id/secret_key。
type clsConfig struct {
	Region       string `json:"region"`
	TopicID      string `json:"topic_id"`
	SecretID     string `json:"secret_id"`
	SecretKey    string `json:"secret_key"`
	Timeout      string `json:"timeout"`
	CompressType string `json:"compress_type"`
}

// clsIndexField 描述一个需要建立键值索引的字段及其索引类型。
type clsIndexField struct {
	Key  string
	Type string // "text" 或 "long"
}

// clsIndexFields 是需要建索引的字段清单，是索引契约的单一事实源。
// 四个正文/头字段不建索引：列表接口不回带正文，建索引既无用又增加索引量。
var clsIndexFields = []clsIndexField{
	{Key: "id", Type: "text"},
	{Key: "method", Type: "text"},
	{Key: "path", Type: "text"},
	{Key: "model", Type: "text"},
	{Key: clsFieldProviderModelID, Type: "long"},
	{Key: "api_key_hash", Type: "text"},
	{Key: "error", Type: "text"},
	{Key: "status_code", Type: "long"},
	{Key: "latency_ms", Type: "long"},
	{Key: "ttft_ms", Type: "long"},
	{Key: "stream", Type: "text"},
	{Key: "truncated", Type: "text"},
}

// 说明：时间范围由 SearchLog 的 From/To 参数过滤（日志时间戳），不走 CQL，
// 因此 created_at 不需要建索引；它只作为字段写入，供详情接口还原时间。

// 落库字段名；与 esDoc 的 snake_case 视图保持一致。
const (
	clsFieldID              = "id"
	clsFieldCreatedAt       = "created_at"
	clsFieldMethod          = "method"
	clsFieldPath            = "path"
	clsFieldModel           = "model"
	clsFieldProviderModelID = "provider_model_id"
	clsFieldAPIKeyHash      = "api_key_hash"
	clsFieldStatusCode      = "status_code"
	clsFieldLatencyMS       = "latency_ms"
	clsFieldTTFTMS          = "ttft_ms"
	clsFieldStream          = "stream"
	clsFieldRequestBody     = "request_body"
	clsFieldResponseBody    = "response_body"
	clsFieldRequestHeaders  = "request_headers"
	clsFieldResponseHeaders = "response_headers"
	clsFieldError           = "error"
	clsFieldTruncated       = "truncated"
)

// clsConn 是 Init 一次性装配好的不可变连接态。
type clsConn struct {
	client       *cls.Client
	topicID      string
	compressType string
}

// clsPlugin 持有连接态；mu 只保护 conn 指针与 closed 标志的发布。
type clsPlugin struct {
	mu     sync.RWMutex
	conn   *clsConn
	closed bool
}

var (
	_ Plugin = (*clsPlugin)(nil)
	_ Reader = (*clsPlugin)(nil)
)

func init() {
	Register("cls", func() Plugin { return &clsPlugin{} })
}

func (*clsPlugin) Name() string { return "cls" }

// parseCLSConfig 先写默认值再用 raw 覆盖；解码用 DisallowUnknownFields，拼错的键在启动期
// 直接报错而不是被忽略。不提供 retention_days：保留期由 CLS 生命周期配置负责。
func parseCLSConfig(raw json.RawMessage) (clsConfig, error) {
	cfg := clsConfig{Timeout: defaultCLSTimeout}
	if len(raw) > 0 {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return clsConfig{}, errors.New("cls config must be a JSON object")
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			return clsConfig{}, fmt.Errorf("invalid cls config: %w", err)
		}
	}
	switch {
	case cfg.Region == "":
		return clsConfig{}, errors.New("cls region must not be empty")
	case cfg.TopicID == "":
		return clsConfig{}, errors.New("cls topic_id must not be empty")
	case cfg.SecretID == "":
		return clsConfig{}, errors.New("cls secret_id must not be empty")
	case cfg.SecretKey == "":
		return clsConfig{}, errors.New("cls secret_key must not be empty")
	}
	switch cfg.CompressType {
	case "", "lz4", "zstd":
	default:
		return clsConfig{}, fmt.Errorf("cls compress_type %q must be empty, lz4 or zstd", cfg.CompressType)
	}
	timeout, err := time.ParseDuration(cfg.Timeout)
	if err != nil {
		return clsConfig{}, fmt.Errorf("invalid cls timeout: %w", err)
	}
	if timeout <= 0 {
		return clsConfig{}, errors.New("cls timeout must be positive")
	}
	return cfg, nil
}

// Init 解析配置、装配 SDK 客户端，再探测索引：缺失时自动创建，失败拒绝启动。
func (p *clsPlugin) Init(ctx context.Context, raw json.RawMessage) error {
	cfg, err := parseCLSConfig(raw)
	if err != nil {
		return err
	}
	timeout, _ := time.ParseDuration(cfg.Timeout) // parseCLSConfig 已校验

	credential := common.NewCredential(cfg.SecretID, cfg.SecretKey)
	cpf := profile.NewClientProfile()
	// SendOctetStream（UploadLog 走它）要求 TC3 签名 + POST，二者必须显式设置。
	cpf.SignMethod = "TC3-HMAC-SHA256"
	cpf.HttpProfile.Endpoint = clsEndpoint
	cpf.HttpProfile.ReqMethod = "POST"
	cpf.HttpProfile.ReqTimeout = int(timeout / time.Second) // 单位是秒
	client, err := cls.NewClient(credential, cfg.Region, cpf)
	if err != nil {
		return fmt.Errorf("create cls client: %w", err)
	}

	conn := &clsConn{client: client, topicID: cfg.TopicID, compressType: cfg.CompressType}
	if err := ensureCLSIndex(ctx, conn); err != nil {
		return err
	}

	p.mu.Lock()
	p.conn = conn
	p.closed = false
	p.mu.Unlock()
	return nil
}

// clsErrorCode 取 SDK 错误的业务错误码；非 SDK 错误返回空串。
func clsErrorCode(err error) string {
	var sdkErr *tcerr.TencentCloudSDKError
	if errors.As(err, &sdkErr) {
		return sdkErr.Code
	}
	return ""
}

// isCLSIndexMissing 判断 DescribeIndex 的错误是否为「索引不存在」，需要创建。
func isCLSIndexMissing(err error) bool {
	return strings.HasSuffix(clsErrorCode(err), ".IndexNotExist")
}

// ensureCLSIndex 探测索引：不存在时创建；存在时校验字段类型并补齐缺失字段
// （保留已有规则）。字段类型不符直接报错——索引类型决定检索语义（long 必须是数字、
// text 走分词），类型错了筛选会静默失效，这比启动失败更难排查。
func ensureCLSIndex(ctx context.Context, c *clsConn) error {
	req := cls.NewDescribeIndexRequest()
	req.TopicId = common.StringPtr(c.topicID)
	resp, err := c.client.DescribeIndexWithContext(ctx, req)
	if err != nil {
		if !isCLSIndexMissing(err) {
			return fmt.Errorf("describe cls index: %w", err)
		}
		return modifyCLSIndex(ctx, c, nil)
	}
	existingType := map[string]string{}
	if resp.Response != nil && resp.Response.Rule != nil && resp.Response.Rule.KeyValue != nil {
		for _, kv := range resp.Response.Rule.KeyValue.KeyValues {
			if kv.Key == nil || kv.Value == nil || kv.Value.Type == nil {
				continue
			}
			existingType[*kv.Key] = *kv.Value.Type
		}
	}
	missing := false
	for _, f := range clsIndexFields {
		got, ok := existingType[f.Key]
		if !ok {
			missing = true
			continue
		}
		if got != f.Type {
			return fmt.Errorf("cls index field %q has type %q, require %q", f.Key, got, f.Type)
		}
	}
	if !missing {
		return nil
	}
	return modifyCLSIndex(ctx, c, resp.Response.Rule)
}

// modifyCLSIndex 在现有规则上补齐缺失字段后整体写回。rule 为 nil 表示索引尚不存在。
// 这里只追加缺失字段：字段类型已在 ensureCLSIndex 校验过，不符会在调用前失败。
func modifyCLSIndex(ctx context.Context, c *clsConn, rule *cls.RuleInfo) error {
	keyValues := make([]*cls.KeyValueInfo, 0, len(clsIndexFields))
	present := map[string]bool{}
	if rule != nil && rule.KeyValue != nil {
		// 保留运维已配置的规则，只追加缺失字段。
		for _, kv := range rule.KeyValue.KeyValues {
			if kv.Key == nil {
				continue
			}
			keyValues = append(keyValues, kv)
			present[*kv.Key] = true
		}
	}
	for _, f := range clsIndexFields {
		if present[f.Key] {
			continue
		}
		keyValues = append(keyValues, &cls.KeyValueInfo{
			Key: common.StringPtr(f.Key),
			Value: &cls.ValueInfo{
				Type:      common.StringPtr(f.Type),
				SqlFlag:   common.BoolPtr(true),
				Tokenizer: common.StringPtr(clsTokenizerFor(f.Type)),
			},
		})
	}
	newRule := &cls.RuleInfo{KeyValue: &cls.RuleKeyValueInfo{KeyValues: keyValues}}
	if rule != nil {
		newRule.FullText = rule.FullText
		newRule.Tag = rule.Tag
	}
	req := cls.NewModifyIndexRequest()
	req.TopicId = common.StringPtr(c.topicID)
	req.Status = common.BoolPtr(true)
	req.Rule = newRule
	if _, err := c.client.ModifyIndexWithContext(ctx, req); err != nil {
		return fmt.Errorf("modify cls index: %w", err)
	}
	return nil
}

// clsTokenizerFor 返回索引类型对应的分词方式：long 不需要分词，text 用默认分词。
func clsTokenizerFor(indexType string) string {
	if indexType == "long" {
		return ""
	}
	return "/"
}

// acquire 在关闭后或未初始化时返回良性错误。
func (p *clsPlugin) acquire() (*clsConn, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closed {
		return nil, errCLSClosed
	}
	if p.conn == nil {
		return nil, errCLSNotInitialized
	}
	return p.conn, nil
}

// Retention 恒为 0：核心不启动清理循环，保留期交给 CLS 主题的生命周期配置。
func (*clsPlugin) Retention() time.Duration { return 0 }

// Prune 是空操作：CLS 无按条件删除能力，保留期由主题生命周期配置负责。
func (*clsPlugin) Prune(_ context.Context, _ time.Time) (int64, error) { return 0, nil }

// Close 幂等、并发安全：Init 失败后调用也安全。SDK 无显式 Close，这里只置位。
func (p *clsPlugin) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	return nil
}

// clsEntryFields 把 Entry 转成落库的 key/value 列表（值一律为字符串）。
func clsEntryFields(e Entry) []pbEntry {
	created := e.CreatedAt.UTC()
	if created.IsZero() {
		created = time.Now().UTC()
	}
	return []pbEntry{
		{clsFieldID, e.ID},
		{clsFieldCreatedAt, strconv.FormatInt(created.UnixMilli(), 10)},
		{clsFieldMethod, e.Method},
		{clsFieldPath, e.Path},
		{clsFieldModel, e.Model},
		{clsFieldProviderModelID, strconv.FormatUint(uint64(e.ProviderModelID), 10)},
		{clsFieldAPIKeyHash, e.APIKeyHash},
		{clsFieldStatusCode, strconv.Itoa(e.StatusCode)},
		{clsFieldLatencyMS, strconv.Itoa(e.LatencyMS)},
		{clsFieldTTFTMS, strconv.Itoa(e.TTFTMS)},
		{clsFieldStream, strconv.FormatBool(e.Stream)},
		{clsFieldRequestBody, e.RequestBody},
		{clsFieldResponseBody, e.ResponseBody},
		{clsFieldRequestHeaders, e.RequestHeaders},
		{clsFieldResponseHeaders, e.ResponseHeaders},
		{clsFieldError, e.Error},
		{clsFieldTruncated, strconv.FormatBool(e.Truncated)},
	}
}

// clsPBFieldOverhead 是每个字段在 protobuf 编码里除 key/value 之外的固定开销：
// key tag、key 长度、value tag、value 长度各自最多约 1~5 字节，取保守的 10 字节。
// 服务端限制的是解码后 LogGroup 的 value 总和，但为了不贴着上限，这里把编码开销
// 一并算进预算，属于安全方向的偏保守估算。
const clsPBFieldOverhead = 10

// clsEntryBytes 估算一条 Entry 落库后占用的字节数（key + value + 每字段编码开销），
// 用于 5MB 拆批。
func clsEntryBytes(e Entry) int {
	n := 0
	for _, f := range clsEntryFields(e) {
		n += len(f.Key) + len(f.Value) + clsPBFieldOverhead
	}
	return n
}

// clsSplitBatches 按单 LogGroup 的字节上限切分 entries，保证每批不超过上限。
// 单条自身就超限时仍单独成批：它会被服务端拒绝，但不会拖累其它条目。
func clsSplitBatches(entries []Entry) [][]Entry {
	var batches [][]Entry
	cur := make([]Entry, 0, len(entries))
	curBytes := 0
	for _, e := range entries {
		size := clsEntryBytes(e)
		if len(cur) > 0 && curBytes+size > clsMaxValueBytes {
			batches = append(batches, cur)
			cur = make([]Entry, 0, len(entries))
			curBytes = 0
		}
		cur = append(cur, e)
		curBytes += size
	}
	if len(cur) > 0 {
		batches = append(batches, cur)
	}
	return batches
}

// clsUpload 把一批 Entry 编码成一个 LogGroupList 并调用 UploadLog。
func clsUpload(ctx context.Context, c *clsConn, entries []Entry) error {
	logs := make([]pbLog, 0, len(entries))
	for _, e := range entries {
		created := e.CreatedAt.UTC()
		if created.IsZero() {
			created = time.Now().UTC()
		}
		logs = append(logs, pbLog{TimeMs: created.UnixMilli(), Contents: clsEntryFields(e)})
	}
	body := pbLogGroupList(logs)

	req := cls.NewUploadLogRequest()
	req.TopicId = common.StringPtr(c.topicID)
	if c.compressType != "" {
		req.CompressType = common.StringPtr(c.compressType)
	}
	if _, err := c.client.UploadLogWithContext(ctx, req, body); err != nil {
		return fmt.Errorf("cls upload log: %w", err)
	}
	return nil
}

// Write 按字节预算拆批，逐批调用 UploadLog。某批失败不中断后续批次——一条超大条目
// 被服务端拒绝时，不应连坐同批其它条目；返回首个错误供写入器告警。
func (p *clsPlugin) Write(ctx context.Context, entries []Entry) error {
	if len(entries) == 0 {
		return nil
	}
	c, err := p.acquire()
	if err != nil {
		return err
	}
	var firstErr error
	for _, batch := range clsSplitBatches(entries) {
		if err := clsUpload(ctx, c, batch); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// clsQuote 用双引号包裹检索值并转义内部的双引号与反斜杠，避免检索语句注入。
func clsQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

// clsEscapeTerm 转义 CQL 查询串里的特殊符号，使自由文本按字面检索而不被解析为
// 检索语法。`|` 尤其危险：它会开启 SQL 管道。这里用反斜杠转义 CQL 文档列出的
// 特殊字符（+ - && || ! ( ) { } [ ] ^ " ~ * ? : \ 以及管道符），空白字符保持原样。
func clsEscapeTerm(s string) string {
	var b strings.Builder
	b.Grow(len(s) * 2)
	for _, r := range s {
		switch r {
		case '\\', '+', '-', '!', '(', ')', '{', '}', '[', ']', '^', '"', '~', '*', '?', ':', '|', '&':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// buildCLSQuery 把 Query 映射为 CQL 检索条件（不含时间范围，时间走 From/To）。
// CQL 不支持 [a TO b] 区间，数值范围写成 field>=a AND field<=b。
func buildCLSQuery(q Query) string {
	parts := make([]string, 0, 8)
	if q.APIKeyHash != "" {
		parts = append(parts, clsFieldAPIKeyHash+":"+clsQuote(q.APIKeyHash))
	}
	if q.Model != "" {
		parts = append(parts, clsFieldModel+":"+clsQuote(q.Model))
	}
	if q.ProviderModelID > 0 {
		parts = append(parts, clsFieldProviderModelID+":"+strconv.FormatUint(uint64(q.ProviderModelID), 10))
	}
	if q.Path != "" {
		parts = append(parts, clsFieldPath+":"+clsQuote(q.Path))
	}
	if q.StatusCode != 0 {
		parts = append(parts, clsFieldStatusCode+":"+strconv.Itoa(q.StatusCode))
	}
	if q.Stream != nil {
		parts = append(parts, clsFieldStream+":"+clsQuote(strconv.FormatBool(*q.Stream)))
	}
	if q.MinLatencyMS > 0 {
		parts = append(parts, clsFieldLatencyMS+">="+strconv.Itoa(q.MinLatencyMS))
	}
	if q.MaxLatencyMS > 0 {
		parts = append(parts, clsFieldLatencyMS+"<="+strconv.Itoa(q.MaxLatencyMS))
	}
	if q.Q != "" {
		// q 是自由文本，原样拼接会被 CLS 当作 CQL 解析：`|` 会开启 SQL 管道，
		// 改变返回列甚至切到统计模式。这里转义 CQL 的特殊符号，让整段按字面检索。
		parts = append(parts, clsEscapeTerm(q.Q))
	}
	if len(parts) == 0 {
		return "*"
	}
	return strings.Join(parts, " AND ")
}

// clsWindow 把 Query 的时间范围归一化成左闭右开 [from, to) 的毫秒时间戳；
// 缺省时查最近 clsDefaultWindow。
func clsWindow(q Query) (fromMs, toMs int64) {
	now := time.Now().UTC()
	to := now
	if q.End != nil {
		to = q.End.UTC()
	}
	from := to.Add(-defaultCLSWindow)
	if q.Start != nil {
		from = q.Start.UTC()
	}
	return from.UnixMilli(), to.UnixMilli()
}

// decodeCLSDoc 把 SearchLog 返回的 LogJson 还原成 esDoc（缺失字段留零值）。
func decodeCLSDoc(raw string) esDoc {
	var doc esDoc
	_ = json.Unmarshal([]byte(raw), &doc)
	return doc
}

// Search 先查结果页，再发一次 count(*) 拿总数；count 失败降级为 0。
func (p *clsPlugin) Search(ctx context.Context, q Query) (Page, error) {
	empty := Page{Rows: []Row{}}
	c, err := p.acquire()
	if err != nil {
		return empty, err
	}
	page, pageSize := q.Page, q.PageSize
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = clsDefaultPageSize
	}
	if pageSize > clsMaxPageSize {
		return empty, fmt.Errorf("cls page_size must not exceed %d", clsMaxPageSize)
	}
	fromMs, toMs := clsWindow(q)
	condition := buildCLSQuery(q)
	if len(condition) > clsMaxQueryBytes {
		return empty, fmt.Errorf("cls search condition exceeds %d bytes", clsMaxQueryBytes)
	}

	resp, err := p.searchOnce(ctx, c, condition, fromMs, toMs, pageSize, (page-1)*pageSize)
	if err != nil {
		return empty, err
	}
	out := Page{Rows: make([]Row, 0), Page: page, PageSize: pageSize}
	if resp.Response != nil {
		for _, r := range resp.Response.Results {
			if r.LogJson == nil {
				continue
			}
			// CLS 返回的是全字段 JSON，无法在服务端裁剪；解码后立刻投影成 Row，
			// 让四个正文/头字段尽快脱离 scope，符合 Row「列表不回带正文」的契约。
			out.Rows = append(out.Rows, decodeCLSDoc(*r.LogJson).toRow())
		}
	}
	if total, ok := p.searchCount(ctx, c, condition, fromMs, toMs); ok {
		out.Total = total
	}
	return out, nil
}

// searchOnce 发一次原始日志检索；limit<=0 时不设 Limit（取服务端默认）。
func (p *clsPlugin) searchOnce(ctx context.Context, c *clsConn, condition string, fromMs, toMs int64, limit, offset int) (*cls.SearchLogResponse, error) {
	req := cls.NewSearchLogRequest()
	req.TopicId = common.StringPtr(c.topicID)
	req.From = common.Int64Ptr(fromMs)
	req.To = common.Int64Ptr(toMs)
	req.QueryString = common.StringPtr(condition)
	req.QuerySyntax = common.Uint64Ptr(clsQuerySyntaxCQL)
	req.Sort = common.StringPtr("desc")
	if limit > 0 {
		req.Limit = common.Int64Ptr(int64(limit))
	}
	if offset > 0 {
		req.Offset = common.Uint64Ptr(uint64(offset))
	}
	resp, err := c.client.SearchLogWithContext(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("cls search log: %w", err)
	}
	return resp, nil
}

// searchCount 用 "<条件> | select count(*) as cnt" 统计总数；失败返回 ok=false。
func (p *clsPlugin) searchCount(ctx context.Context, c *clsConn, condition string, fromMs, toMs int64) (int64, bool) {
	req := cls.NewSearchLogRequest()
	req.TopicId = common.StringPtr(c.topicID)
	req.From = common.Int64Ptr(fromMs)
	req.To = common.Int64Ptr(toMs)
	req.QueryString = common.StringPtr(condition + " | select count(*) as " + clsCountColumn)
	req.QuerySyntax = common.Uint64Ptr(clsQuerySyntaxCQL)
	req.UseNewAnalysis = common.BoolPtr(true)
	resp, err := c.client.SearchLogWithContext(ctx, req)
	if err != nil || resp.Response == nil {
		return 0, false
	}
	for _, rec := range resp.Response.AnalysisRecords {
		if rec == nil {
			continue
		}
		// AnalysisRecords 每条形如 {"cnt":"12"}，count 值可能是字符串或数字。
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(*rec), &m); err != nil {
			continue
		}
		raw, ok := m[clsCountColumn]
		if !ok {
			continue
		}
		if n, err := strconv.ParseInt(strings.Trim(string(raw), `"`), 10, 64); err == nil {
			return n, true
		}
	}
	return 0, false
}

// Get 按 id 在最近窗口内精确查一条；未命中返回 ErrNotFound。
func (p *clsPlugin) Get(ctx context.Context, id string) (*Entry, error) {
	c, err := p.acquire()
	if err != nil {
		return nil, err
	}
	fromMs, toMs := clsWindow(Query{})
	condition := clsFieldID + ":" + clsQuote(id)

	resp, err := p.searchOnce(ctx, c, condition, fromMs, toMs, 10, 0)
	if err != nil {
		return nil, err
	}
	if resp.Response == nil {
		return nil, ErrNotFound
	}
	for _, r := range resp.Response.Results {
		if r.LogJson == nil {
			continue
		}
		doc := decodeCLSDoc(*r.LogJson)
		if doc.ID == "" {
			doc.ID = id
		}
		if doc.ID == id {
			e := doc.toEntry()
			return &e, nil
		}
	}
	return nil, ErrNotFound
}
