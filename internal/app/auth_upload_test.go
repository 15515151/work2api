package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"work2api/internal/workbuddy/models"
)

func TestAdminUploadImportsAccountArray(t *testing.T) {
	o, _ := newDNSFailoverOrch(t, &failingUpstream{})
	o.wb.ProjectAuths = t.TempDir()
	o.wb.Catalog = models.NewWithCatalogClient(o.wb.Pool, o.db, &http.Client{Transport: catalogTransport{}})
	s := NewServer(o)
	expires := time.Now().Add(time.Hour).Unix()
	body, err := json.Marshal([]map[string]any{
		{"uid": "upload-one", "nickname": "one", "access_token": "upload-token-one", "refresh_token": "upload-refresh-one", "domain": "www.workbuddy.cn", "expires_at": expires},
		{"uid": "upload-two", "nickname": "two", "access_token": "upload-token-two", "refresh_token": "upload-refresh-two", "domain": "www.workbuddy.cn", "expires_at": expires},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/admin/accounts/upload", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	s.adminUpload(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("upload failed: %d %s", recorder.Code, recorder.Body.String())
	}
	var result struct {
		OK       bool `json:"ok"`
		Imported int  `json:"imported"`
		Failed   int  `json:"failed"`
		Results  []struct {
			OK             bool   `json:"ok"`
			UID            string `json:"uid"`
			ModelsVerified bool   `json:"models_verified"`
		} `json:"results"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Imported != 2 || result.Failed != 0 || len(result.Results) != 2 {
		t.Fatalf("unexpected upload result: %+v", result)
	}
	for index, uid := range []string{"upload-one", "upload-two"} {
		if !result.Results[index].OK || result.Results[index].UID != uid || !result.Results[index].ModelsVerified {
			t.Fatalf("unexpected item result: %+v", result.Results[index])
		}
	}
}
