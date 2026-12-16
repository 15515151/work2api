package runtime

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

func normalizeAuthUploads(data []byte) ([]map[string]any, error) {
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	if len(data) == 0 {
		return nil, errors.New("凭据文件为空")
	}
	switch data[0] {
	case '[':
		var entries []json.RawMessage
		if err := json.Unmarshal(data, &entries); err != nil {
			return nil, errors.New("凭据文件不是合法 JSON")
		}
		return normalizeAuthEntries(entries)
	case '{':
		var root map[string]json.RawMessage
		if err := json.Unmarshal(data, &root); err != nil {
			return nil, errors.New("凭据文件不是合法 JSON")
		}
		if raw, ok := root["accounts"]; ok {
			var entries []json.RawMessage
			if err := json.Unmarshal(raw, &entries); err != nil {
				return nil, errors.New("accounts 字段必须是账号数组")
			}
			return normalizeAuthEntries(entries)
		}
		doc, err := normalizeAuthEntry(data)
		if err != nil {
			return nil, err
		}
		return []map[string]any{doc}, nil
	default:
		return nil, errors.New("凭据文件不是合法 JSON")
	}
}

func normalizeAuthEntries(entries []json.RawMessage) ([]map[string]any, error) {
	if len(entries) == 0 {
		return nil, errors.New("凭据文件中没有账号")
	}
	docs := make([]map[string]any, 0, len(entries))
	for index, entry := range entries {
		doc, err := normalizeAuthEntry(entry)
		if err != nil {
			return nil, fmt.Errorf("第 %d 个账号：%w", index+1, err)
		}
		docs = append(docs, doc)
	}
	return docs, nil
}

func normalizeAuthEntry(raw []byte) (map[string]any, error) {
	doc, err := decodeAuthObject(raw)
	if err != nil {
		return nil, errors.New("账号项不是合法 JSON 对象")
	}
	if session, ok := doc["session"].(map[string]any); ok {
		if uid := strings.TrimSpace(firstAuthString(doc, "uid")); uid != "" {
			if account, ok := session["account"].(map[string]any); ok && strings.TrimSpace(firstAuthString(account, "uid")) == "" {
				account["uid"] = uid
			}
		}
		return normalizeCanonicalSession(session)
	}
	if _, ok := doc["auth"]; ok {
		return normalizeCanonicalSession(doc)
	}
	if _, ok := doc["account"]; ok {
		return normalizeCanonicalSession(doc)
	}
	return normalizeFlatSession(doc)
}

func decodeAuthObject(raw []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var doc map[string]any
	if err := decoder.Decode(&doc); err != nil || doc == nil {
		return nil, errors.New("not a JSON object")
	}
	return doc, nil
}

func normalizeCanonicalSession(doc map[string]any) (map[string]any, error) {
	account, ok := doc["account"].(map[string]any)
	if !ok {
		return nil, errors.New("auth 文件中缺少 account.uid")
	}
	uid := strings.TrimSpace(firstAuthString(account, "uid"))
	if uid == "" {
		return nil, errors.New("auth 文件中缺少 uid")
	}
	account["uid"] = uid
	auth, ok := doc["auth"].(map[string]any)
	if !ok {
		return nil, errors.New("auth 文件中缺少 auth")
	}
	accessToken := strings.TrimSpace(firstAuthString(auth, "accessToken"))
	if accessToken == "" {
		return nil, errors.New("auth 文件中缺少 accessToken")
	}
	auth["accessToken"] = accessToken
	return doc, nil
}

func normalizeFlatSession(doc map[string]any) (map[string]any, error) {
	uid := strings.TrimSpace(firstAuthString(doc, "uid"))
	if uid == "" {
		return nil, errors.New("凭据中缺少 uid")
	}
	accessToken := strings.TrimSpace(firstAuthString(doc, "access_token", "accessToken"))
	if accessToken == "" {
		return nil, errors.New("凭据中缺少 access_token")
	}
	refreshToken := strings.TrimSpace(firstAuthString(doc, "refresh_token", "refreshToken"))
	domain := strings.TrimSpace(firstAuthString(doc, "domain"))
	enterpriseID := strings.TrimSpace(firstAuthString(doc, "enterprise_id", "enterpriseId"))

	auth := map[string]any{"accessToken": accessToken}
	if refreshToken != "" {
		auth["refreshToken"] = refreshToken
	}
	if domain != "" {
		auth["domain"] = domain
	}
	if enterpriseID != "" {
		auth["enterpriseId"] = enterpriseID
	}
	if deviceToken := strings.TrimSpace(firstAuthString(doc, "device_token", "deviceToken")); deviceToken != "" {
		auth["deviceToken"] = deviceToken
	}
	if tokenType := strings.TrimSpace(firstAuthString(doc, "token_type", "tokenType")); tokenType != "" {
		auth["tokenType"] = tokenType
	}
	if expiresAt, ok := authExpiryMillis(doc); ok {
		auth["expiresAt"] = expiresAt
	} else if expiry, ok := jwtExpirySeconds(accessToken); ok {
		auth["expiresAt"] = expiry * 1000
	}

	account := map[string]any{"uid": uid}
	if nickname, ok := stringValue(doc["nickname"]); ok && nickname != "" {
		account["nickname"] = nickname
	}
	if enterpriseID != "" {
		account["enterpriseId"] = enterpriseID
	}
	return map[string]any{"auth": auth, "account": account}, nil
}

func authExpiryMillis(doc map[string]any) (int64, bool) {
	for _, key := range []string{"expires_at", "expiresAt"} {
		value, ok := doc[key]
		if !ok {
			continue
		}
		if millis, ok := expiryMillis(value); ok {
			return millis, true
		}
	}
	return 0, false
}

func expiryMillis(value any) (int64, bool) {
	number, ok := numericValue(value)
	if !ok || number <= 0 {
		return 0, false
	}
	if number < 1e12 {
		number *= 1000
	}
	if number > float64(math.MaxInt64) {
		return 0, false
	}
	return int64(math.Round(number)), true
}

func jwtExpirySeconds(token string) (int64, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || len(parts[1]) > 32768 {
		return 0, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0, false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var claims map[string]any
	if decoder.Decode(&claims) != nil {
		return 0, false
	}
	expiry, ok := numericValue(claims["exp"])
	if !ok || expiry <= 0 || expiry > float64(math.MaxInt64) {
		return 0, false
	}
	return int64(expiry), true
}

func firstAuthString(doc map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := stringValue(doc[key]); ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func stringValue(value any) (string, bool) {
	switch item := value.(type) {
	case string:
		return item, true
	case json.Number:
		return item.String(), true
	case float64:
		if !math.IsNaN(item) && !math.IsInf(item, 0) && math.Trunc(item) == item {
			return strconv.FormatInt(int64(item), 10), true
		}
	}
	return "", false
}

func numericValue(value any) (float64, bool) {
	var number float64
	switch item := value.(type) {
	case json.Number:
		parsed, err := item.Float64()
		if err != nil {
			return 0, false
		}
		number = parsed
	case float64:
		number = item
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(item), 64)
		if err != nil {
			return 0, false
		}
		number = parsed
	default:
		return 0, false
	}
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, false
	}
	return number, true
}
