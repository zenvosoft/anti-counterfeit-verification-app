// Package handlers connects the web pages and the API to the domain.
package handlers

import (
	"time"

	"zenvosoft.com/anti-counterfeit-verification-app/internal/domain"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/auth"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/web"
)

type server struct {
	svc   *domain.Service
	proxy bool // a reverse proxy adds the address of the visitor
}

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service, proxy bool) {
	s := &server{svc: svc, proxy: proxy}

	app.Public("GET /check", s.checkForm)
	app.Public("POST /check", s.check)
	app.Public("GET /report", s.reportForm)
	app.Public("POST /report", s.report)
	app.Public("GET /thanks", s.thanks)

	app.Page("GET /dashboard", auth.Viewer, s.dashboard)
	app.Page("GET /cases", auth.Viewer, s.caseList)
	app.Page("GET /cases/export.csv", auth.Viewer, s.caseExport)
	app.Page("GET /cases/{id}", auth.Viewer, s.caseView)
	app.Page("POST /cases/{id}/close", auth.Operator, act(s.caseClose))
	app.Page("GET /checks", auth.Viewer, s.checkList)
	app.Page("GET /checks/export.csv", auth.Viewer, s.checkExport)
	app.Page("GET /stats", auth.Viewer, s.stats)
	app.Page("GET /stats/export.csv", auth.Viewer, s.statsExport)

	app.Page("GET /unit", auth.Viewer, s.unitView)
	app.Page("POST /unit/find", auth.Viewer, s.unitFind)
	app.Page("POST /unit/block", auth.Operator, s.unitBlock)

	app.Page("GET /batches", auth.Viewer, s.batchList)
	app.Page("GET /batches/new", auth.Supervisor, s.batchNew)
	app.Page("POST /batches/new", auth.Supervisor, s.batchCreate)
	app.Page("GET /batches/{id}", auth.Viewer, s.batchView)
	app.Page("GET /batches/{id}/edit", auth.Supervisor, s.batchEdit)
	app.Page("POST /batches/{id}/edit", auth.Supervisor, s.batchUpdate)
	app.Page("POST /batches/{id}/codes", auth.Supervisor, s.batchCodes)
	app.Page("POST /batches/{id}/import", auth.Supervisor, s.batchImport)
	app.Page("POST /batches/{id}/status", auth.Supervisor, act(s.batchStatus))
	app.Page("POST /batches/{id}/block", auth.Operator, act(s.batchBlock))
	app.Page("POST /batches/{id}/unblock", auth.Supervisor, act(s.batchUnblock))

	app.Page("GET /products", auth.Viewer, s.productList)
	app.Page("GET /products/new", auth.Supervisor, s.productNew)
	app.Page("POST /products/new", auth.Supervisor, s.productSave)
	app.Page("GET /products/{id}/edit", auth.Supervisor, s.productEdit)
	app.Page("POST /products/{id}/edit", auth.Supervisor, s.productSave)
	app.Page("GET /settings", auth.Supervisor, s.settingsForm)
	app.Page("POST /settings", auth.Supervisor, s.settingsSave)

	app.API("POST /api/v1/checks", auth.Operator, s.apiCheck)
	app.API("GET /api/v1/cases", auth.Viewer, s.apiCases)
	app.API("GET /api/v1/batches", auth.Viewer, s.apiBatches)
	app.API("POST /api/v1/batches/{id}/release", auth.Supervisor, s.apiRelease)
}

type dashboardPage struct {
	domain.Dashboard
	Bars []web.Point
}

func (s *server) dashboard(c *web.Ctx) error {
	d, err := s.svc.Overview()
	if err != nil {
		return err
	}
	p := dashboardPage{Dashboard: d}
	for _, x := range d.Days {
		p.Bars = append(p.Bars, web.Point{Label: x.Date.Format("Mon 2 Jan"), Value: float64(x.Checks)})
	}
	return c.Render("dashboard", "Dashboard", p)
}

type listPage struct {
	F      *web.Form
	Rows   any
	Pager  web.Pager
	Opt    map[string][]web.Option
	Export string
}

func plain(texts []string) []web.Option {
	out := make([]web.Option, 0, len(texts))
	for _, t := range texts {
		out = append(out, web.Option{Value: t, Label: t})
	}
	return out
}

func (s *server) productOptions(activeOnly bool) ([]web.Option, error) {
	rows, err := s.svc.Products("", activeOnly)
	out := make([]web.Option, 0, len(rows))
	for _, p := range rows {
		out = append(out, web.Option{Value: web.IDString(p.ID), Label: p.Label()})
	}
	return out, err
}

var results = []web.Option{
	{Value: domain.First, Label: "First check"}, {Value: domain.Again, Label: "Same visitor again"}, {Value: domain.Repeat, Label: "Checked before"}, {Value: domain.Suspicious, Label: "Suspicious"},
	{Value: domain.Early, Label: "Not released"}, {Value: domain.Blocked, Label: "Blocked"}, {Value: domain.Recalled, Label: "Recalled"}, {Value: domain.Unknown, Label: "Unknown code"},
}

// filter reads the filters of the list of checks and of the statistics.
func filter(c *web.Ctx) domain.CheckFilter {
	f := domain.CheckFilter{Q: c.Query("q"), Result: c.Query("result"), Country: c.Query("country"), Product: queryInt(c, "product"), From: queryDate(c, "from"), To: queryDate(c, "to")}
	if !f.To.IsZero() {
		f.To = f.To.AddDate(0, 0, 1)
	}
	return f
}

func (s *server) checkList(c *web.Ctx) error {
	rows, err := s.svc.Checks(filter(c))
	if err != nil {
		return err
	}
	d := listPage{F: query(c, "q", "result", "country", "product", "from", "to"), Export: exportLink(c, "/checks/export.csv"), Opt: map[string][]web.Option{"result": results}}
	if d.Opt["product"], err = s.productOptions(false); err != nil {
		return err
	}
	d.Rows, d.Pager = web.Paginate(c, rows, 50)
	return c.Render("checks", "Checks", d)
}

func (s *server) checkExport(c *web.Ctx) error {
	rows, err := s.svc.Checks(filter(c))
	if err != nil {
		return err
	}
	out := make([][]string, 0, len(rows))
	for _, r := range rows {
		no := ""
		if r.Serial > 0 {
			no = whole(r.Serial)
		}
		out = append(out, []string{r.CreatedAt.UTC().Format(time.RFC3339), r.ResultText(), r.Product.SKU, r.Product.Name, r.Batch.Number, no, r.Country, r.Via, r.Hint})
	}
	return c.CSV("checks.csv", []string{"time_utc", "result", "sku", "product", "batch", "number", "country", "via", "start_of_unknown_code"}, out)
}

var statsBy = []web.Option{{Value: "product", Label: "Product"}, {Value: "batch", Label: "Batch"}, {Value: "country", Label: "Country"}, {Value: "month", Label: "Month"}}

type statsPage struct {
	F      *web.Form
	By     []web.Option
	Rows   []domain.Stat
	Total  domain.Stat
	Bars   []web.Point
	Export string
}

func (s *server) statsData(c *web.Ctx) (d statsPage, err error) {
	from, to := period(c)
	by := c.Query("by")
	if by == "" {
		by = "product"
	}
	d.F = web.NewForm(map[string]string{"from": web.FormatDate(from), "to": web.FormatDate(to), "by": by})
	d.By, d.Export = statsBy, exportLink(c, "/stats/export.csv")
	d.Rows, d.Total, err = s.svc.Stats(domain.CheckFilter{From: from, To: to.AddDate(0, 0, 1)}, by)
	for _, r := range d.Rows[:min(12, len(d.Rows))] {
		d.Bars = append(d.Bars, web.Point{Label: r.Key, Value: float64(r.Checks)})
	}
	return d, err
}

func (s *server) stats(c *web.Ctx) error {
	d, err := s.statsData(c)
	if err != nil {
		return err
	}
	return c.Render("stats", "Statistics", d)
}

func (s *server) statsExport(c *web.Ctx) error {
	d, err := s.statsData(c)
	if err != nil {
		return err
	}
	out := make([][]string, 0, len(d.Rows))
	for _, r := range d.Rows {
		out = append(out, []string{r.Key, whole(int64(r.Checks)), whole(int64(r.First)), whole(int64(r.Repeat)), whole(int64(r.Bad)), whole(int64(r.Unknown))})
	}
	return c.CSV("check-statistics.csv", []string{d.F.Get("by"), "checks", "first", "repeated", "warned", "unknown"}, out)
}

func (s *server) settingsForm(c *web.Ctx) error {
	v, err := s.svc.Settings()
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{
		"public_url": v.PublicURL, "limit": whole(v.Limit), "misses": whole(v.Misses), "visitors": whole(v.Visitors), "late_days": whole(v.LateDays),
		"keep_days": whole(v.KeepDays), "contact": v.Contact, "privacy": v.Privacy,
	})
	return c.Render("settings", "Limits and texts", editPage{F: f, Title: "Limits and texts"})
}

func (s *server) settingsSave(c *web.Ctx) error {
	f := c.Form()
	in := domain.Settings{
		PublicURL: f.Text("public_url", "Address", 200, false), Limit: f.Int("limit", "Checks", 1, 10_000, true), Misses: f.Int("misses", "Unknown codes", 1, 1000, true),
		Visitors: f.Int("visitors", "Visitors", 1, 10_000, true), LateDays: f.Int("late_days", "Days", 0, 3650, false), KeepDays: f.Int("keep_days", "Storage time", 1, 3650, true),
		Contact: f.Text("contact", "Contact", 300, false), Privacy: f.Text("privacy", "Privacy", 1000, false),
	}
	return submit(c, "settings", editPage{F: f, Title: "Limits and texts"}, func() (string, string, error) {
		return "/settings", "Saved.", s.svc.SaveSettings(c.Actor(), in)
	})
}
