package handler

import (
	"errors"
	"net/http"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/logic"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/types"
	"MuXiFresh-Be-2.0/common/greet/response"
	"MuXiFresh-Be-2.0/common/xerr"
	"github.com/zeromicro/go-zero/rest/httpx"
)

func SendVerificationCodeHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.SendEmailCodeReq
		if err := httpx.Parse(r, &req); err != nil {
			httpx.Error(w, err)
			return
		}

		l := logic.NewSendVerificationCodeLogic(r.Context(), svcCtx)
		resp, err := l.SendVerificationCode(&req)
		var codeErr *xerr.CodeError
		if errors.As(err, &codeErr) && codeErr.GetErrCode() == xerr.TOO_MANY_REQUESTS_ERROR {
			response.WriteError(w, err, http.StatusTooManyRequests)
			return
		}
		response.Response(w, resp, err)
	}
}
