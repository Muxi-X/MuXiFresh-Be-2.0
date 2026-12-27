package logic

import (
	"context"
	"testing"

	form "MuXiFresh-Be-2.0/app/form/model"
	"MuXiFresh-Be-2.0/app/task/cmd/rpc/comment/pb"
	taskmodel "MuXiFresh-Be-2.0/app/task/model"
	user "MuXiFresh-Be-2.0/app/userauth/model"
	"MuXiFresh-Be-2.0/common/globalKey"

	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"google.golang.org/grpc/metadata"
)

// fakeCommentModel：内嵌接口，只重写测试路径用到的方法（FindOne/Insert/Delete）
type fakeCommentModel struct {
	taskmodel.CommentModel
	findOneFn            func(ctx context.Context, id string) (*taskmodel.Comment, error)
	findBySubmissionIDFn func(ctx context.Context, submissionID string) ([]*taskmodel.Comment, error)
	insertFn             func(ctx context.Context, data *taskmodel.Comment) error
	deleteFn             func(ctx context.Context, id string) (int64, error)
}

func (f *fakeCommentModel) FindOne(ctx context.Context, id string) (*taskmodel.Comment, error) {
	return f.findOneFn(ctx, id)
}

func (f *fakeCommentModel) FindBySubmissionID(ctx context.Context, submissionID string) ([]*taskmodel.Comment, error) {
	if f.findBySubmissionIDFn != nil {
		return f.findBySubmissionIDFn(ctx, submissionID)
	}
	return []*taskmodel.Comment{}, nil
}

func (f *fakeCommentModel) Insert(ctx context.Context, data *taskmodel.Comment) error {
	if f.insertFn != nil {
		return f.insertFn(ctx, data)
	}
	return nil
}

func (f *fakeCommentModel) Delete(ctx context.Context, id string) (int64, error) {
	if f.deleteFn != nil {
		return f.deleteFn(ctx, id)
	}
	return 1, nil
}

// callerCtx 构造携带调用者身份的 incoming context（与 API 层注入的 metadata 同键）
func callerCtx(t *testing.T, callerID string) context.Context {
	t.Helper()
	return metadata.NewIncomingContext(context.Background(), metadata.Pairs(callerIDKey, callerID))
}

type missingForms struct {
	form.EntryFormModel
	err error
}

func (m missingForms) FindOne(context.Context, string) (*form.EntryForm, error) { return nil, m.err }
func TestReadCommentsWithoutForm(t *testing.T) {
	uid := primitive.NewObjectID()
	u := &user.UserInfo{Name: "成员", UserType: globalKey.Normal}
	s := newTestSvcCtx(&taskmodel.Submission{UserId: uid}, nil, u, nil)
	s.CommentModel = &fakeCommentModel{findBySubmissionIDFn: func(context.Context, string) ([]*taskmodel.Comment, error) {
		return []*taskmodel.Comment{{UserId: uid, Content: "hello"}}, nil
	}}
	l := NewGetSubmissionCommentLogic(callerCtx(t, uid.Hex()), s)
	for _, e := range []error{nil, form.ErrNotFound, context.DeadlineExceeded} {
		if e != nil {
			u.EntryFormID = primitive.NewObjectID()
			s.EntryFormModel = missingForms{err: e}
		}
		r, err := l.GetSubmissionComment(&pb.GetSubmissionCommentReq{})
		if e == context.DeadlineExceeded {
			if err != e {
				t.Fatal(err)
			}
			continue
		}
		if err != nil || len(r.Comments) != 1 || r.Comments[0].Group != "" || r.Comments[0].Content != "hello" || r.Comments[0].Name != u.Name {
			t.Fatal(r, err)
		}
	}
}

func TestCommentCompensationAndDeleteMiss(t *testing.T) {
	uid, sid, parent := primitive.NewObjectID(), primitive.NewObjectID(), primitive.NewObjectID()
	for _, reply := range []bool{true, false} {
		for _, miss := range []bool{true, false} {
			ctx, cancel := context.WithCancel(callerCtx(t, uid.Hex()))
			s := newTestSvcCtx(&taskmodel.Submission{ID: sid}, nil, &user.UserInfo{UserType: globalKey.Admin}, nil)
			inserted := primitive.NewObjectID()
			deleted := false
			c := &fakeCommentModel{
				findOneFn: func(context.Context, string) (*taskmodel.Comment, error) {
					return &taskmodel.Comment{ID: parent, SubmissionID: sid, UserId: uid}, nil
				},
				insertFn: func(_ context.Context, data *taskmodel.Comment) error { data.ID = inserted; return nil },
				deleteFn: func(ctx context.Context, id string) (int64, error) {
					if id == parent.Hex() {
						return 0, nil
					}
					if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil || id != inserted.Hex() {
						t.Fatal(ctx, id)
					}
					deleted = true
					return 1, nil
				}}
			s.CommentModel = c
			s.SubmissionModel.(*fakeSubmissionModel).updateFn = func(context.Context, *taskmodel.Submission) (*mongo.UpdateResult, error) {
				cancel()
				if miss {
					return &mongo.UpdateResult{}, nil
				}
				return nil, context.Canceled
			}
			if _, err := NewDelSubmissionCommentLogic(ctx, s).DelSubmissionComment(&pb.DelSubmissionCommentReq{CommentID: parent.Hex()}); err != taskmodel.ErrNotFound {
				t.Fatal(err)
			}
			var err error
			if reply {
				_, err = NewReplySubmissionCommentLogic(ctx, s).ReplySubmissionComment(&pb.ReplySubmissionCommentReq{SubmissionID: sid.Hex(), FatherID: parent.Hex()})
			} else {
				_, err = NewSetSubmissionCommentLogic(ctx, s).SetSubmissionComment(&pb.SetSubmissionCommentReq{SubmissionID: sid.Hex()})
			}
			cancel()
			if !deleted || (miss && err != taskmodel.ErrNotFound) || (!miss && err != context.Canceled) {
				t.Fatal(reply, miss, deleted, err)
			}
		}
	}
}
