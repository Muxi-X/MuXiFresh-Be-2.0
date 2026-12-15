package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"MuXiFresh-Be-2.0/app/review/cmd/api/internal/svc"
)

func TestExportReviewExcelHandlerParseErrorIsNon2xxBusinessResponse(t *testing.T) {
	handler := ExportReviewExcelHandler(&svc.ServiceContext{})
	req := httptest.NewRequest(http.MethodPost, "/review/export", strings.NewReader("{"))
	rec := httptest.NewRecorder()

	handler(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for parse error, got %d", rec.Code)
	}
	var body struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Code != -1 || body.Msg != "参数错误" {
		t.Fatalf("unexpected body: %+v", body)
	}
}
