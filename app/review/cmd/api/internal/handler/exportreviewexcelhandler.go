package handler

import (
	"context"
	"errors"
	"net/http"
	"time"

	"MuXiFresh-Be-2.0/app/review/cmd/api/internal/logic"
	"MuXiFresh-Be-2.0/app/review/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/review/cmd/api/internal/types"
	"MuXiFresh-Be-2.0/common/greet/response"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// 一键导出 Excel（包含每个组的名单）
func ExportReviewExcelHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 1*time.Minute)
		defer cancel()
		var req types.ExportReviewExcelReq
		if err := httpx.Parse(r, &req); err != nil {
			response.WriteError(w, errors.New("参数错误"), http.StatusBadRequest)
			return
		}

		l := logic.NewExportReviewExcelLogic(ctx, svcCtx)
		buf, fileName, err := l.ExportReviewExcel(&req)
		if err != nil {
			response.WriteError(w, err, http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
		w.Header().Set("Content-Disposition", "attachment; filename="+fileName)
		w.WriteHeader(http.StatusOK)
		w.Write(buf.Bytes())
	}
}
