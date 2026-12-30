package logic

import (
	formModel "MuXiFresh-Be-2.0/app/form/model"
	"MuXiFresh-Be-2.0/app/review/cmd/api/internal/svc"
	"MuXiFresh-Be-2.0/app/review/cmd/api/internal/types"
	"MuXiFresh-Be-2.0/app/user/cmd/rpc/user/userclient"
	"MuXiFresh-Be-2.0/common/convert"
	"MuXiFresh-Be-2.0/common/ctxData"
	"MuXiFresh-Be-2.0/common/globalKey"
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/xuri/excelize/v2"
	"github.com/zeromicro/go-zero/core/logx"
	"strconv"
	"time"
)

type ExportReviewExcelLogic struct {
	logx.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

// 一键导出 Excel（包含每个组的名单）
func NewExportReviewExcelLogic(ctx context.Context, svcCtx *svc.ServiceContext) *ExportReviewExcelLogic {
	return &ExportReviewExcelLogic{
		Logger: logx.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

// ExportReviewExcel 导出审阅名单 Excel。全量（group 为空或 All）时首个工作表为
// 包含全部记录的「全部」，其后按组拆表；指定具体组时仅导出该组。
func (l *ExportReviewExcelLogic) ExportReviewExcel(req *types.ExportReviewExcelReq) (*bytes.Buffer, string, error) {
	//管理员认证
	getUserTypeResp, err := l.svcCtx.UserClient.GetUserType(l.ctx, &userclient.GetUserTypeReq{
		UserId: ctxData.GetUserIdFromCtx(l.ctx),
	})
	if err != nil {
		return nil, "", err
	}
	if getUserTypeResp.UserType != globalKey.Admin && getUserTypeResp.UserType != globalKey.SuperAdmin {
		return nil, "", errors.New("permission denied")
	}

	// 届次窗口与 form 的 CycleOf 分界对齐（含春招 6/30 边界），与 GetReview 共用
	startTime, endTime, cycles := formModel.ReviewWindow(req.Year, req.Season)

	rows, err := buildReviewRows(l.ctx, l.svcCtx, groupFilter(req.Group), req.School, req.Grade, req.Status, startTime, endTime, cycles)
	if err != nil {
		return nil, "", err
	}
	// --- 生成 Excel ---
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()

	sheets := buildExportSheets(req.Group, rows)

	headers := []string{"姓名", "年级", "学校", "组别", "性别", "专业", "电话", "QQ", "报名表ID", "录取状态", "知识储备", "报名理由", "自我简介", "附加问题", "面试评价"}

	for idx, s := range sheets {
		if idx == 0 {
			if err := f.SetSheetName("Sheet1", s.name); err != nil {
				return nil, "", err
			}
		} else {
			if _, err := f.NewSheet(s.name); err != nil {
				return nil, "", err
			}
		}
		for i, h := range headers {
			colName, err := headerColumnName(i)
			if err != nil {
				return nil, "", err
			}
			if err := f.SetCellValue(s.name, colName+"1", h); err != nil {
				return nil, "", err
			}
		}
		for rowIdx, r := range s.rows {
			row := strconv.Itoa(rowIdx + 2)
			values := []interface{}{
				r.Name, r.Grade, r.School, convert.GroupCvtChinese(r.Group), r.Gender,
				r.Major, r.Phone, r.QQ, r.FormID, r.AdmissionStatus, r.Understanding,
				r.Reason, r.SelfIntro, r.ExtraQuestion, r.InterviewComment,
			}
			for colIdx, value := range values {
				colName, err := headerColumnName(colIdx)
				if err != nil {
					return nil, "", err
				}
				if err := f.SetCellValue(s.name, colName+row, value); err != nil {
					return nil, "", err
				}
			}
		}
	}

	buf, err := f.WriteToBuffer()
	if err != nil {
		return nil, "", err
	}
	fileName := fmt.Sprintf("review_%d_%s.xlsx", time.Now().Unix(), uuid.New().String())
	return buf, fileName, nil
}

// headerColumnName 返回 Excel 列名（A..Z, AA..），避免超过 26 列时列名非法。
func headerColumnName(zeroBasedIndex int) (string, error) {
	return excelize.ColumnNumberToName(zeroBasedIndex + 1)
}

// groupNames 是导出按组拆 sheet 时的固定顺序与中文表名。
var groupNames = []struct{ en, cn string }{
	{"Product", "产品组"},
	{"Design", "设计组"},
	{"Frontend", "前端组"},
	{"Backend", "后端组"},
	{"Android", "安卓组"},
	{"Operation", "运营组"},
}

// exportSheet 是导出的一个工作表：name 为表名，rows 为该表数据。
type exportSheet struct {
	name string
	rows []types.Row
}

// buildExportSheets 按请求的 group 产出有序工作表列表。
// 全量导出（group 为空或 All）时，首个工作表为包含全部记录的"全部"表，
// 其后按 groupNames 顺序为各组拆表；指定具体组时只含该组；未知组回退为各组拆表。
func buildExportSheets(group string, rows []types.Row) []exportSheet {
	byGroup := make(map[string][]types.Row)
	for _, r := range rows {
		byGroup[r.Group] = append(byGroup[r.Group], r)
	}

	if group == "" || isGroupAll(group) {
		sheets := make([]exportSheet, 0, len(groupNames)+1)
		sheets = append(sheets, exportSheet{name: "全部", rows: rows})
		for _, g := range groupNames {
			sheets = append(sheets, exportSheet{name: g.cn, rows: byGroup[g.en]})
		}
		return sheets
	}

	for _, g := range groupNames {
		if g.en == group {
			return []exportSheet{{name: g.cn, rows: byGroup[g.en]}}
		}
	}

	sheets := make([]exportSheet, 0, len(groupNames))
	for _, g := range groupNames {
		sheets = append(sheets, exportSheet{name: g.cn, rows: byGroup[g.en]})
	}
	return sheets
}
