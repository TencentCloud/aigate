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

// 本文件是 cls 插件的进程内 mock 测试：用 httptest.NewTLSServer 模拟 CLS 云 API，
// 按 X-TC-Action 分发 DescribeIndex / ModifyIndex / SearchLog / UploadLog，端到端覆盖
// Init 的索引探测与创建、Write 的 5MB 拆批、Search 的分页与 count、Get 与 ErrNotFound。
package requestlog

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
)

// mockCLS 是进程内的 CLS 云 API mock，记录收到的请求以便断言。
type mockCLS struct {
	mu sync.Mutex

	// indexExists 控制 DescribeIndex 首次返回：false 时返回 IndexNotExist。
	indexExists bool
	// existingFields 是 DescribeIndex 返回的已有索引字段（key -> Type）。
	existingFields map[string]string
	// failDescribe / failModify / failUpload / failSearch 让对应 action 返回错误。
	failDescribe bool
	failModify   bool
	failUpload   bool
	failSearch   bool
	// searchResults / searchTotal 控制 SearchLog 的结果与 count。
	searchResults []string
	searchTotal   int64
	failCount     bool

	describeCalls int
	modifyCalls   int
	uploadCalls   int
	searchCalls   int
	// uploadBodies 记录每次 UploadLog 的 body 字节数。
	uploadBodies []int
	// lastSearchQuery 记录最后一次原始日志检索的 QueryString。
	lastSearchQuery string
	lastLimit       int64
	lastOffset      uint64
	// modifyFields 记录最后一次 ModifyIndex 提交的索引字段（key -> Type）。
	modifyFields map[string]string
}

func (m *mockCLS) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		action := r.Header.Get("X-TC-Action")
		m.mu.Lock()
		defer m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch action {
		case "DescribeIndex":
			m.describeCalls++
			if m.failDescribe {
				writeCLSError(w, "AuthFailure.SignatureFailure", "bad signature")
				return
			}
			if !m.indexExists {
				writeCLSError(w, "ResourceNotFound.IndexNotExist", "index not exist")
				return
			}
			kvs := make([]map[string]any, 0, len(m.existingFields))
			for k, typ := range m.existingFields {
				kvs = append(kvs, map[string]any{"Key": k, "Value": map[string]any{"Type": typ}})
			}
			writeCLSResponse(w, map[string]any{
				"TopicId": "t1",
				"Rule":    map[string]any{"KeyValue": map[string]any{"KeyValues": kvs}},
			})
		case "ModifyIndex":
			m.modifyCalls++
			if m.failModify {
				writeCLSError(w, "FailedOperation", "modify failed")
				return
			}
			body, _ := readAll(r)
			var req struct {
				Rule struct {
					KeyValue struct {
						KeyValues []struct {
							Key   string
							Value struct {
								Type string
							}
						}
					}
				}
			}
			if err := json.Unmarshal(body, &req); err != nil {
				t.Errorf("decode ModifyIndex request: %v", err)
			}
			m.modifyFields = make(map[string]string, len(req.Rule.KeyValue.KeyValues))
			for _, kv := range req.Rule.KeyValue.KeyValues {
				m.modifyFields[kv.Key] = kv.Value.Type
			}
			writeCLSResponse(w, map[string]any{"TopicId": "t1"})
		case "UploadLog":
			m.uploadCalls++
			body, _ := readAll(r)
			m.uploadBodies = append(m.uploadBodies, len(body))
			if m.failUpload {
				writeCLSError(w, "FailedOperation.WriteQpsLimit", "write limit")
				return
			}
			writeCLSResponse(w, map[string]any{})
		case "SearchLog":
			m.searchCalls++
			var req struct {
				QueryString    string
				Limit          int64
				Offset         uint64
				UseNewAnalysis bool
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode SearchLog request: %v", err)
			}
			if m.failSearch {
				writeCLSError(w, "FailedOperation.SearchTimeout", "search timeout")
				return
			}
			if req.UseNewAnalysis {
				if m.failCount {
					writeCLSError(w, "FailedOperation.QueryError", "count failed")
					return
				}
				writeCLSResponse(w, map[string]any{
					"AnalysisRecords": []string{`{"cnt":"` + strconv.FormatInt(m.searchTotal, 10) + `"}`},
				})
				return
			}
			m.lastSearchQuery = req.QueryString
			m.lastLimit = req.Limit
			m.lastOffset = req.Offset
			results := make([]map[string]any, 0, len(m.searchResults))
			for _, js := range m.searchResults {
				results = append(results, map[string]any{"Time": 1, "LogJson": js})
			}
			writeCLSResponse(w, map[string]any{"Results": results, "ListOver": true})
		default:
			t.Errorf("unexpected action %q", action)
			writeCLSError(w, "InvalidAction", "unknown")
		}
	}
}

func readAll(r *http.Request) ([]byte, error) {
	defer r.Body.Close()
	return io.ReadAll(r.Body)
}

func writeCLSResponse(w http.ResponseWriter, body map[string]any) {
	body["RequestId"] = "req-test"
	_ = json.NewEncoder(w).Encode(map[string]any{"Response": body})
}

func writeCLSError(w http.ResponseWriter, code, msg string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"Response": map[string]any{
			"Error":     map[string]any{"Code": code, "Message": msg},
			"RequestId": "req-test",
		},
	})
}

// startMockCLS 启动 mock 并把 SDK 的 endpoint 与 HTTP client 指向它。
func startMockCLS(t *testing.T, m *mockCLS) {
	t.Helper()
	srv := httptest.NewTLSServer(m.handler(t))
	t.Cleanup(srv.Close)

	oldEndpoint := clsEndpoint
	oldClient := common.DefaultHttpClient
	clsEndpoint = srv.Listener.Addr().String()
	// 让 SDK 信任 mock 的自签证书。
	common.DefaultHttpClient = srv.Client()
	t.Cleanup(func() {
		clsEndpoint = oldEndpoint
		common.DefaultHttpClient = oldClient
	})
}

func newTestCLSConfig() []byte {
	return []byte(`{"region":"ap-guangzhou","topic_id":"t1","secret_id":"id","secret_key":"key","timeout":"5s"}`)
}

func TestCLSInitCreatesIndexWhenMissing(t *testing.T) {
	m := &mockCLS{indexExists: false}
	startMockCLS(t, m)

	p := &clsPlugin{}
	if err := p.Init(context.Background(), newTestCLSConfig()); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	if m.describeCalls != 1 {
		t.Errorf("DescribeIndex calls = %d, want 1", m.describeCalls)
	}
	if m.modifyCalls != 1 {
		t.Errorf("ModifyIndex calls = %d, want 1", m.modifyCalls)
	}
}

func TestCLSInitSkipsIndexWhenComplete(t *testing.T) {
	fields := make(map[string]string, len(clsIndexFields))
	for _, f := range clsIndexFields {
		fields[f.Key] = f.Type
	}
	m := &mockCLS{indexExists: true, existingFields: fields}
	startMockCLS(t, m)

	p := &clsPlugin{}
	if err := p.Init(context.Background(), newTestCLSConfig()); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	if m.modifyCalls != 0 {
		t.Errorf("ModifyIndex calls = %d, want 0 (index already complete)", m.modifyCalls)
	}
}

func TestCLSInitRejectsWrongIndexType(t *testing.T) {
	// status_code 需要 long，建成 text 时必须拒绝启动，否则数值筛选会静默失效。
	fields := make(map[string]string, len(clsIndexFields))
	for _, f := range clsIndexFields {
		fields[f.Key] = f.Type
	}
	fields["status_code"] = "text"
	m := &mockCLS{indexExists: true, existingFields: fields}
	startMockCLS(t, m)

	p := &clsPlugin{}
	if err := p.Init(context.Background(), newTestCLSConfig()); err == nil {
		t.Fatal("Init() = nil, want error when an index field type mismatches")
	}
}

func TestCLSInitFillsMissingIndexFields(t *testing.T) {
	m := &mockCLS{indexExists: true, existingFields: map[string]string{"id": "text"}}
	startMockCLS(t, m)

	p := &clsPlugin{}
	if err := p.Init(context.Background(), newTestCLSConfig()); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	if m.modifyCalls != 1 {
		t.Errorf("ModifyIndex calls = %d, want 1 (missing fields)", m.modifyCalls)
	}
	if got := m.modifyFields["provider_model_id"]; got != "long" {
		t.Errorf("ModifyIndex provider_model_id type = %q, want %q", got, "long")
	}
	if got := m.modifyFields["id"]; got != "text" {
		t.Errorf("ModifyIndex 应保留已有字段 id type = %q, want %q", got, "text")
	}
}

func TestCLSInitRejectsAuthFailure(t *testing.T) {
	m := &mockCLS{indexExists: true, failDescribe: true}
	startMockCLS(t, m)

	p := &clsPlugin{}
	if err := p.Init(context.Background(), newTestCLSConfig()); err == nil {
		t.Fatal("Init() = nil, want error on auth failure")
	}
}

func TestCLSInitRejectsInvalidConfig(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"missing region", `{"topic_id":"t","secret_id":"i","secret_key":"k"}`},
		{"missing topic", `{"region":"r","secret_id":"i","secret_key":"k"}`},
		{"missing secret", `{"region":"r","topic_id":"t"}`},
		{"unknown key", `{"region":"r","topic_id":"t","secret_id":"i","secret_key":"k","retention_days":7}`},
		{"bad compress", `{"region":"r","topic_id":"t","secret_id":"i","secret_key":"k","compress_type":"gzip"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseCLSConfig(json.RawMessage(tc.raw)); err == nil {
				t.Fatalf("parseCLSConfig(%s) = nil, want error", tc.raw)
			}
		})
	}
}

func TestCLSWriteSplitsByByteBudget(t *testing.T) {
	m := &mockCLS{indexExists: true}
	startMockCLS(t, m)
	p := &clsPlugin{}
	if err := p.Init(context.Background(), newTestCLSConfig()); err != nil {
		t.Fatalf("Init() error: %v", err)
	}

	big := Entry{ID: "b", RequestBody: string(make([]byte, clsMaxValueBytes/2+1))}
	if err := p.Write(context.Background(), []Entry{big, big}); err != nil {
		t.Fatalf("Write() error: %v", err)
	}
	if m.uploadCalls != 2 {
		t.Errorf("UploadLog calls = %d, want 2 (split by 5MB)", m.uploadCalls)
	}
}

func TestCLSWriteSmallBatchSingleCall(t *testing.T) {
	m := &mockCLS{indexExists: true}
	startMockCLS(t, m)
	p := &clsPlugin{}
	if err := p.Init(context.Background(), newTestCLSConfig()); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	entries := []Entry{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	if err := p.Write(context.Background(), entries); err != nil {
		t.Fatalf("Write() error: %v", err)
	}
	if m.uploadCalls != 1 {
		t.Errorf("UploadLog calls = %d, want 1", m.uploadCalls)
	}
}

func TestCLSWritePropagatesError(t *testing.T) {
	m := &mockCLS{indexExists: true, failUpload: true}
	startMockCLS(t, m)
	p := &clsPlugin{}
	if err := p.Init(context.Background(), newTestCLSConfig()); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	if err := p.Write(context.Background(), []Entry{{ID: "a"}}); err == nil {
		t.Fatal("Write() = nil, want error when UploadLog fails")
	}
}

func TestCLSSearchPaginationAndCount(t *testing.T) {
	doc := `{"id":"rid","created_at":"2026-12-07T10:00:00Z","model":"gpt-4","provider_model_id":22,"status_code":200}`
	m := &mockCLS{indexExists: true, searchResults: []string{doc}, searchTotal: 42}
	startMockCLS(t, m)
	p := &clsPlugin{}
	if err := p.Init(context.Background(), newTestCLSConfig()); err != nil {
		t.Fatalf("Init() error: %v", err)
	}

	page, err := p.Search(context.Background(), Query{Page: 3, PageSize: 20, Model: "gpt-4", ProviderModelID: 22})
	if err != nil {
		t.Fatalf("Search() error: %v", err)
	}
	if page.Total != 42 {
		t.Errorf("Total = %d, want 42", page.Total)
	}
	if page.Page != 3 || page.PageSize != 20 {
		t.Errorf("page = %d/%d, want 3/20", page.Page, page.PageSize)
	}
	if len(page.Rows) != 1 || page.Rows[0].ID != "rid" {
		t.Fatalf("Rows = %+v, want one row id=rid", page.Rows)
	}
	if page.Rows[0].ProviderModelID != 22 {
		t.Errorf("Row.ProviderModelID = %d, want 22", page.Rows[0].ProviderModelID)
	}
	if m.lastLimit != 20 || m.lastOffset != 40 {
		t.Errorf("Limit/Offset = %d/%d, want 20/40", m.lastLimit, m.lastOffset)
	}
	if m.lastSearchQuery != `model:"gpt-4" AND provider_model_id:22` {
		t.Errorf("QueryString = %q, want %q", m.lastSearchQuery, `model:"gpt-4" AND provider_model_id:22`)
	}
}

func TestCLSSearchCountFailureDegradesToZero(t *testing.T) {
	doc := `{"id":"rid"}`
	m := &mockCLS{indexExists: true, searchResults: []string{doc}, failCount: true}
	startMockCLS(t, m)
	p := &clsPlugin{}
	if err := p.Init(context.Background(), newTestCLSConfig()); err != nil {
		t.Fatalf("Init() error: %v", err)
	}

	page, err := p.Search(context.Background(), Query{Page: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("Search() error: %v", err)
	}
	if page.Total != 0 {
		t.Errorf("Total = %d, want 0 when count fails", page.Total)
	}
	if len(page.Rows) != 1 {
		t.Errorf("Rows = %d, want results still returned", len(page.Rows))
	}
}

func TestCLSSearchRejectsOversizePage(t *testing.T) {
	m := &mockCLS{indexExists: true}
	startMockCLS(t, m)
	p := &clsPlugin{}
	if err := p.Init(context.Background(), newTestCLSConfig()); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	if _, err := p.Search(context.Background(), Query{PageSize: clsMaxPageSize + 1}); err == nil {
		t.Fatal("Search() = nil, want error when page_size exceeds cap")
	}
}

func TestCLSSearchPropagatesError(t *testing.T) {
	m := &mockCLS{indexExists: true, failSearch: true}
	startMockCLS(t, m)
	p := &clsPlugin{}
	if err := p.Init(context.Background(), newTestCLSConfig()); err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	if _, err := p.Search(context.Background(), Query{Page: 1, PageSize: 10}); err == nil {
		t.Fatal("Search() = nil, want error when SearchLog fails")
	}
}

func TestCLSGetHitAndMiss(t *testing.T) {
	doc := `{"id":"rid","request_body":"{}","response_body":"{}"}`
	m := &mockCLS{indexExists: true, searchResults: []string{doc}}
	startMockCLS(t, m)
	p := &clsPlugin{}
	if err := p.Init(context.Background(), newTestCLSConfig()); err != nil {
		t.Fatalf("Init() error: %v", err)
	}

	e, err := p.Get(context.Background(), "rid")
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if e.ID != "rid" || e.RequestBody != "{}" {
		t.Errorf("Get() = %+v, want id=rid with body", e)
	}

	m.mu.Lock()
	m.searchResults = nil
	m.mu.Unlock()
	if _, err := p.Get(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get(missing) error = %v, want ErrNotFound", err)
	}
}

func TestCLSPruneAndRetention(t *testing.T) {
	p := &clsPlugin{}
	if got := p.Retention(); got != 0 {
		t.Errorf("Retention() = %v, want 0", got)
	}
	n, err := p.Prune(context.Background(), time.Now())
	if n != 0 || err != nil {
		t.Errorf("Prune() = (%d, %v), want (0, nil)", n, err)
	}
}

func TestCLSClosedPlugin(t *testing.T) {
	p := &clsPlugin{}
	if err := p.Write(context.Background(), []Entry{{ID: "a"}}); !errors.Is(err, errCLSNotInitialized) {
		t.Errorf("Write on uninitialized plugin = %v, want errCLSNotInitialized", err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	if err := p.Write(context.Background(), []Entry{{ID: "a"}}); !errors.Is(err, errCLSClosed) {
		t.Errorf("Write on closed plugin = %v, want errCLSClosed", err)
	}
}
