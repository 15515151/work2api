package runtime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"work2api/internal/config"
	"work2api/internal/store"
)

func TestNormalizeAuthUploadsConvertsFlatAccountArray(t *testing.T) {
	input := []byte(`[
		{
			"enterprise_id": "",
			"nickname": "account-one",
			"phone": "13800000000",
			"uid": "uid-one",
			"access_token": "access-one",
			"refresh_token": "refresh-one",
			"domain": "www.workbuddy.cn",
			"expires_at": 1799839778,
			"realm": "cn",
			"terminal_type": "web",
			"token_source": "oneid_login"
		},
		{
			"enterprise_id": "enterprise-two",
			"nickname": "account-two",
			"uid": "uid-two",
			"access_token": "access-two",
			"refresh_token": "refresh-two",
			"domain": "www.workbuddy.cn",
			"expires_at": 1800012577000
		}
	]`)
	docs, err := normalizeAuthUploads(input)
	if err != nil || len(docs) != 2 {
		t.Fatalf("normalize failed: %d %v", len(docs), err)
	}
	firstAuth := docs[0]["auth"].(map[string]any)
	firstAccount := docs[0]["account"].(map[string]any)
	if firstAuth["accessToken"] != "access-one" || firstAuth["refreshToken"] != "refresh-one" ||
		firstAuth["domain"] != "www.workbuddy.cn" || firstAuth["expiresAt"] != int64(1799839778000) {
		t.Fatal("unexpected normalized auth", firstAuth)
	}
	if firstAccount["uid"] != "uid-one" || firstAccount["nickname"] != "account-one" {
		t.Fatal("unexpected normalized account", firstAccount)
	}
	if _, exists := firstAuth["enterpriseId"]; exists {
		t.Fatal("empty enterprise id should preserve legacy account identity")
	}
	if _, exists := firstAccount["phone"]; exists {
		t.Fatal("unrelated personal data should not be copied")
	}
	secondAuth := docs[1]["auth"].(map[string]any)
	secondAccount := docs[1]["account"].(map[string]any)
	if secondAuth["enterpriseId"] != "enterprise-two" || secondAccount["enterpriseId"] != "enterprise-two" ||
		secondAuth["expiresAt"] != int64(1800012577000) {
		t.Fatal("enterprise or millisecond expiry conversion failed", secondAuth, secondAccount)
	}
}

func TestRegisterAuthUploadsImportsBatch(t *testing.T) {
	runtime, db, authDir := newUploadTestRuntime(t)
	expires := time.Now().Add(24 * time.Hour).Unix()
	payload, _ := json.Marshal([]map[string]any{
		{
			"uid": "batch-one", "nickname": "first", "access_token": "token-one", "refresh_token": "refresh-one",
			"domain": "www.workbuddy.cn", "expires_at": expires, "enterprise_id": "",
		},
		{
			"uid": "batch-two", "nickname": "second", "access_token": "token-two", "refresh_token": "refresh-two",
			"domain": "www.workbuddy.cn", "expires_at": expires, "enterprise_id": "team-two",
		},
	})
	result, uploadErr := runtime.RegisterAuthUploads(payload)
	if uploadErr != nil || result["imported"] != 2 || result["failed"] != 0 {
		t.Fatalf("batch import failed: %v %v", result, uploadErr)
	}
	for _, uid := range []string{"batch-one", "batch-two"} {
		path := filepath.Join(authDir, "workbuddy-"+uid+".info")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var saved map[string]any
		if err := json.Unmarshal(raw, &saved); err != nil {
			t.Fatal(err)
		}
		auth := saved["auth"].(map[string]any)
		if auth["domain"] != "www.workbuddy.cn" || auth["expiresAt"] != float64(expires*1000) {
			t.Fatal("saved credential was not normalized", auth)
		}
		manager := runtime.Manager(uid)
		if manager == nil {
			t.Fatal("manager not registered", uid)
		}
		headers, err := manager.GetHeaders()
		if err != nil || headers["X-User-Id"] != uid || headers["X-Domain"] != "www.workbuddy.cn" {
			t.Fatal("imported credential unusable", uid, headers, err)
		}
		row, err := db.GetAccount(uid)
		if err != nil || row == nil || row["provider"] != "workbuddy" || row["profile"] != "cn-work" {
			t.Fatal("account metadata not persisted", uid, row, err)
		}
	}
	headers, err := runtime.Manager("batch-two").GetHeaders()
	if err != nil || headers["X-Enterprise-Id"] != "team-two" {
		t.Fatal("enterprise identity lost", headers, err)
	}
}

func TestRegisterAuthUploadsReportsPartialFailure(t *testing.T) {
	runtime, db, _ := newUploadTestRuntime(t)
	if _, err := db.UpsertProviderAccount(store.ProviderAccount{UID: "taken", Provider: "trae"}); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal([]map[string]any{
		{"uid": "fresh", "access_token": "fresh-token", "domain": "www.workbuddy.cn", "expires_at": time.Now().Add(time.Hour).Unix()},
		{"uid": "taken", "access_token": "taken-token", "domain": "www.workbuddy.cn", "expires_at": time.Now().Add(time.Hour).Unix()},
	})
	result, uploadErr := runtime.RegisterAuthUploads(payload)
	if uploadErr != nil || result["imported"] != 1 || result["failed"] != 1 {
		t.Fatalf("unexpected partial result: %v %v", result, uploadErr)
	}
	results := result["results"].([]map[string]any)
	if results[0]["ok"] != true || results[1]["ok"] != false || results[1]["error"] != "账号凭据文件冲突，请联系管理员处理" {
		t.Fatal("unexpected item results", results)
	}
	if runtime.Manager("fresh") == nil || runtime.Manager("taken") != nil {
		t.Fatal("partial import registered wrong accounts")
	}
}

func TestRegisterAuthUploadKeepsCanonicalSessionCompatible(t *testing.T) {
	runtime, _, _ := newUploadTestRuntime(t)
	payload, _ := json.Marshal(map[string]any{
		"auth": map[string]any{
			"accessToken": "fixture-access", "refreshToken": "canonical-refresh",
			"domain": "www.workbuddy.cn", "expiresAt": time.Now().Add(time.Hour).UnixMilli(),
		},
		"account": map[string]any{"uid": "canonical", "nickname": "canonical-name"},
	})
	result, uploadErr := runtime.RegisterAuthUpload(payload)
	if uploadErr != nil || result["uid"] != "canonical" || result["added"] != true {
		t.Fatalf("canonical upload regressed: %v %v", result, uploadErr)
	}
	if runtime.Manager("canonical") == nil {
		t.Fatal("canonical credential not registered")
	}
}

func newUploadTestRuntime(t *testing.T) (*Runtime, *store.DB, string) {
	t.Helper()
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	previousRoot := config.PackageRoot
	config.PackageRoot = root
	t.Cleanup(func() { config.PackageRoot = previousRoot })
	db, err := store.New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := New(&config.Config{DataDir: t.TempDir()}, db)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = runtime.Close()
		_ = db.Close()
	})
	return runtime, db, filepath.Join(root, "auths")
}
