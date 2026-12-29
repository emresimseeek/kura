package api

import (
	"context"

	"github.com/emresimseeek/kura/internal/service"
)

func registerReports(r *router) {
	route(r, "POST", "/reports", "Send a report to Kura", func(ctx context.Context, a service.Actor, in *struct{ Body service.ReportInput }) (service.UserReport, error) {
		return r.s.CreateReport(ctx, a, in.Body)
	})
	route(r, "GET", "/reports", "List own reports", func(ctx context.Context, a service.Actor, _ *struct{}) ([]service.UserReport, error) {
		return r.s.ListReports(ctx, a)
	})
	route(r, "POST", "/reports/{number}/answer", "Answer an open question on a report", func(ctx context.Context, a service.Actor, in *struct {
		Number int64 `path:"number"`
		Body   service.ReportAnswerInput
	}) (service.UserReport, error) {
		return r.s.AnswerReport(ctx, a, in.Number, in.Body.Answer, in.Body.QuestionID)
	})
	route(r, "POST", "/issues/{issue}/report/question", "Write to the sender of a report issue", func(ctx context.Context, a service.Actor, in *struct {
		IssuePath
		Body service.ReportQuestionInput
	}) (service.Question, error) {
		return r.s.AskReportSender(ctx, a, in.Issue, in.Body)
	})
}
