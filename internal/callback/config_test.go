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

package callback_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"aigate/internal/callback"
)

func TestLoadRawConfig_FileWins(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cb.json")
	want := []byte(`{"host":"http://lf.local"}`)
	if err := os.WriteFile(path, want, 0o600); err != nil {
		t.Fatalf("写配置文件失败：%v", err)
	}
	got, err := callback.LoadRawConfig(`{"inline":true}`, path)
	if err != nil {
		t.Fatalf("LoadRawConfig 失败：%v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("文件应优先，实得 %q，期望 %q", got, want)
	}
}

func TestLoadRawConfig_EmptyDefaults(t *testing.T) {
	got, err := callback.LoadRawConfig("", "")
	if err != nil {
		t.Fatalf("LoadRawConfig(\"\", \"\") 失败：%v", err)
	}
	if string(got) != "{}" {
		t.Errorf("默认应返回 {}，实得 %q", got)
	}
}

func TestLoadRawConfig_InlineValid(t *testing.T) {
	want := []byte(`{"public_key":"pk","secret_key":"sk"}`)
	got, err := callback.LoadRawConfig(string(want), "")
	if err != nil {
		t.Fatalf("合法内联配置应通过：%v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("应原样返回，实得 %q", got)
	}
}

func TestLoadRawConfig_InvalidInline(t *testing.T) {
	for _, in := range []string{"[]", "not-json", "123", "{bad}"} {
		if _, err := callback.LoadRawConfig(in, ""); err == nil {
			t.Errorf("LoadRawConfig(%q) 应报错", in)
		}
	}
}

func TestLoadRawConfig_MissingFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.json")
	_, err := callback.LoadRawConfig("", missing)
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("文件不存在应包装 os.ErrNotExist，实得 %v", err)
	}
}

func TestLoadRawConfig_InvalidFileContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(path, []byte("[]"), 0o600); err != nil {
		t.Fatalf("写配置文件失败：%v", err)
	}
	if _, err := callback.LoadRawConfig("", path); err == nil {
		t.Fatal("文件内容非 JSON 对象应报错")
	}
}

func TestLoadRawConfig_EmptyFileContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.json")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatalf("写配置文件失败：%v", err)
	}
	if _, err := callback.LoadRawConfig("", path); err == nil {
		t.Fatal("空文件应被拒绝（不是合法 JSON 对象）")
	}
}
