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

package model_test

import (
	"reflect"
	"testing"

	"aigate/internal/model"
)

func TestProtocolListValueAndScan(t *testing.T) {
	want := model.ProtocolList{model.ModelTypeResponses, model.ModelTypeOpenAI}
	value, err := want.Value()
	if err != nil {
		t.Fatalf("Value: %v", err)
	}
	if value != `["openai-responses","openai-completions"]` {
		t.Fatalf("Value() = %v, want JSON array string", value)
	}

	var got model.ProtocolList
	if err := got.Scan(value); err != nil {
		t.Fatalf("Scan(string): %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Scan(string) = %#v, want %#v", got, want)
	}

	var gotBytes model.ProtocolList
	if err := gotBytes.Scan([]byte(`["openai-responses","openai-completions"]`)); err != nil {
		t.Fatalf("Scan([]byte): %v", err)
	}
	if !reflect.DeepEqual(gotBytes, want) {
		t.Fatalf("Scan([]byte) = %#v, want %#v", gotBytes, want)
	}

	emptyValue, err := model.ProtocolList{}.Value()
	if err != nil {
		t.Fatalf("empty Value: %v", err)
	}
	if emptyValue != "" {
		t.Fatalf("empty Value() = %v, want empty string", emptyValue)
	}

	for _, tc := range []struct {
		name string
		src  any
	}{
		{name: "nil", src: nil},
		{name: "empty string", src: ""},
		{name: "legacy bare string", src: "openai-completions"},
		{name: "empty bytes", src: []byte{}},
		{name: "non-string JSON array", src: `[1,2]`},
		{name: "unknown protocol array", src: `["unknown-protocol"]`},
		{name: "mixed family array", src: `["openai-completions","openai-embeddings"]`},
		{name: "unsupported type", src: 42},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := model.ProtocolList{"stale"}
			if err := got.Scan(tc.src); err != nil {
				t.Fatalf("Scan(%#v): %v", tc.src, err)
			}
			if len(got) != 0 {
				t.Fatalf("Scan(%#v) = %#v, want empty list", tc.src, got)
			}
		})
	}
}

func TestProtocolListScanNormalizesValidArray(t *testing.T) {
	var got model.ProtocolList
	if err := got.Scan(`[" openai-completions ", "openai-responses"]`); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	want := model.ProtocolList{model.ModelTypeResponses, model.ModelTypeOpenAI}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Scan = %#v, want normalized %#v", got, want)
	}
}

func TestNormalizeProtocols(t *testing.T) {
	cases := []struct {
		name    string
		in      []string
		want    model.ProtocolList
		wantErr bool
	}{
		{
			name: "single chat protocol stays single",
			in:   []string{model.ModelTypeOpenAI},
			want: model.ProtocolList{model.ModelTypeOpenAI},
		},
		{
			name: "chat protocols sorted by priority",
			in:   []string{model.ModelTypeOpenAI, model.ModelTypeResponses},
			want: model.ProtocolList{model.ModelTypeResponses, model.ModelTypeOpenAI},
		},
		{
			name: "whitespace trimmed and duplicates removed",
			in:   []string{" openai-completions ", model.ModelTypeResponses, model.ModelTypeOpenAI},
			want: model.ProtocolList{model.ModelTypeResponses, model.ModelTypeOpenAI},
		},
		{
			name: "all chat protocols ordered responses anthropic completions",
			in:   []string{model.ModelTypeOpenAI, model.ModelTypeAnthropic, model.ModelTypeResponses},
			want: model.ProtocolList{model.ModelTypeResponses, model.ModelTypeAnthropic, model.ModelTypeOpenAI},
		},
		{
			name: "single non-chat protocol allowed",
			in:   []string{model.ModelTypeEmbeddings},
			want: model.ProtocolList{model.ModelTypeEmbeddings},
		},
		{name: "empty input", in: nil, wantErr: true},
		{name: "no elements", in: []string{}, wantErr: true},
		{name: "empty string element", in: []string{""}, wantErr: true},
		{name: "unknown protocol", in: []string{"unknown-protocol"}, wantErr: true},
		{name: "mixed family", in: []string{model.ModelTypeOpenAI, model.ModelTypeEmbeddings}, wantErr: true},
		{name: "multiple non-chat protocols", in: []string{model.ModelTypeEmbeddings, model.ModelTypeImages}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := model.NormalizeProtocols(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("NormalizeProtocols(%v) = %v, want error", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeProtocols(%v): %v", tc.in, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("NormalizeProtocols(%v) = %#v, want %#v", tc.in, got, tc.want)
			}
		})
	}
}

func TestSelectProtocol(t *testing.T) {
	responses := model.ModelTypeResponses
	completions := model.ModelTypeOpenAI
	anthropic := model.ModelTypeAnthropic

	cases := []struct {
		name      string
		desired   string
		supported model.ProtocolList
		want      string
	}{
		{
			name:      "desired wins even when not first",
			desired:   completions,
			supported: model.ProtocolList{responses, completions},
			want:      completions,
		},
		{
			name:      "desired miss falls back to priority",
			desired:   responses,
			supported: model.ProtocolList{completions, anthropic},
			want:      anthropic,
		},
		{
			name:      "desired miss falls back to priority reversed",
			desired:   responses,
			supported: model.ProtocolList{anthropic, completions},
			want:      anthropic,
		},
		{
			name:      "empty desired falls back to priority",
			desired:   "",
			supported: model.ProtocolList{completions, responses},
			want:      responses,
		},
		{
			name:      "single element set ignores desired",
			desired:   responses,
			supported: model.ProtocolList{completions},
			want:      completions,
		},
		{
			name:      "empty set returns empty",
			desired:   completions,
			supported: nil,
			want:      "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := model.SelectProtocol(tc.desired, tc.supported); got != tc.want {
				t.Fatalf("SelectProtocol(%q, %v) = %q, want %q", tc.desired, tc.supported, got, tc.want)
			}
		})
	}
}

func TestProtocolListContains(t *testing.T) {
	list := model.ProtocolList{model.ModelTypeResponses, model.ModelTypeOpenAI}
	if !list.Contains(model.ModelTypeResponses) {
		t.Fatal("Contains(responses) = false")
	}
	if list.Contains(model.ModelTypeAnthropic) {
		t.Fatal("Contains(anthropic-messages) = true")
	}
	if (model.ProtocolList{}).Contains(model.ModelTypeOpenAI) {
		t.Fatal("empty list Contains(openai-completions) = true")
	}
}
