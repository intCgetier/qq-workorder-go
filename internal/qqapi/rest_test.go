package qqapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := NewClient("app", oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "TOKEN"}))
	client.BaseURL = server.URL
	return client
}

func TestSendGroupTextPassive(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/groups/g1/messages" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "QQBot TOKEN" {
			t.Errorf("auth = %q", got)
		}
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("bad json: %v", err)
		}
		if payload["content"] != "hello" || payload["msg_id"] != "m0" || payload["msg_seq"] != float64(2) {
			t.Errorf("payload = %v", payload)
		}
		_, _ = w.Write([]byte(`{"id":"m1","timestamp":"2026-11-25T10:00:00+08:00"}`))
	})

	msg, err := client.SendGroupText(context.Background(), "g1", "hello", "m0", 2)
	if err != nil {
		t.Fatalf("SendGroupText: %v", err)
	}
	if msg.ID != "m1" {
		t.Errorf("id = %q", msg.ID)
	}
}

func TestUploadGroupFileBase64(t *testing.T) {
	var seen map[string]any
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/groups/g1/files" {
			t.Errorf("path = %s", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &seen)
		_, _ = w.Write([]byte(`{"file_info":"FI","ttl":300,"file_uuid":"u1"}`))
	})

	result, err := client.UploadGroupFile(context.Background(), "g1", "报价.csv", []byte("a,b"), 4)
	if err != nil {
		t.Fatalf("UploadGroupFile: %v", err)
	}
	if result.FileInfo != "FI" || result.TTL != 300 {
		t.Errorf("result = %+v", result)
	}
	if seen["file_type"] != float64(4) || seen["file_name"] != "报价.csv" {
		t.Errorf("payload = %v", seen)
	}
	if seen["srv_send_msg"] != false {
		t.Errorf("srv_send_msg = %v", seen["srv_send_msg"])
	}
	decoded, err := base64.StdEncoding.DecodeString(seen["file_data"].(string))
	if err != nil || string(decoded) != "a,b" {
		t.Errorf("file_data decode = %q, %v", decoded, err)
	}
}

func TestSendGroupMedia(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		if payload["msg_type"] != float64(7) {
			t.Errorf("msg_type = %v", payload["msg_type"])
		}
		media, _ := payload["media"].(map[string]any)
		if media["file_info"] != "FI" {
			t.Errorf("media = %v", payload["media"])
		}
		_, _ = w.Write([]byte(`{"id":"m9"}`))
	})

	if _, err := client.SendGroupMedia(context.Background(), "g1", "FI", "m0", 3); err != nil {
		t.Fatalf("SendGroupMedia: %v", err)
	}
}

func TestUploadRejectsOversize(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("不应发起请求")
	})
	_, err := client.UploadGroupFile(context.Background(), "g1", "big.bin", make([]byte, MaxInlineUpload+1), 4)
	if err == nil || !strings.Contains(err.Error(), "超过直传上限") {
		t.Fatalf("err = %v", err)
	}
}

func TestAPIErrorSurfacesBody(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":304003,"message":"invalid msg_id"}`))
	})
	_, err := client.SendGroupText(context.Background(), "g1", "hi", "bad", 1)
	var apiErr *APIError
	if err == nil || !asAPIError(err, &apiErr) {
		t.Fatalf("err = %v", err)
	}
	if apiErr.Status != 400 || !strings.Contains(apiErr.Body, "304003") {
		t.Errorf("apiErr = %+v", apiErr)
	}
}

func TestC2CPath(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/users/u1/messages" {
			t.Errorf("path = %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"id":"m1"}`))
	})
	if _, err := client.SendC2CText(context.Background(), "u1", "hi", "", 0); err != nil {
		t.Fatalf("SendC2CText: %v", err)
	}
}

func asAPIError(err error, target **APIError) bool {
	for err != nil {
		if e, ok := err.(*APIError); ok {
			*target = e
			return true
		}
		unwrapper, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = unwrapper.Unwrap()
	}
	return false
}
