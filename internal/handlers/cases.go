package handlers

import (
	"fmt"
	"strconv"
	"time"

	"zenvosoft.com/anti-counterfeit-verification-app/internal/domain"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/fault"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/web"
)

var (
	caseKinds = []web.Option{
		{Value: domain.CaseReport, Label: "Report of a buyer"}, {Value: domain.CaseMany, Label: "Many different visitors"}, {Value: domain.CaseLate, Label: "Checked again after a long time"},
		{Value: domain.CaseCountries, Label: "Checked in several countries"}, {Value: domain.CaseMarket, Label: "Outside its markets"}, {Value: domain.CaseEarly, Label: "Checked before release"},
	}
	caseStates = []web.Option{{Value: "closed", Label: "Closed"}, {Value: "all", Label: "All"}}
	verdicts   = []web.Option{{Value: domain.Counterfeit, Label: "Counterfeit"}, {Value: domain.Harmless, Label: "Harmless"}, {Value: domain.Unclear, Label: "Not clear"}}
)

func queryInt(c *web.Ctx, name string) int64 {
	n, err := strconv.ParseInt(c.Query(name), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func (s *server) caseList(c *web.Ctx) error {
	rows, err := s.svc.Cases(c.Query("q"), c.Query("kind"), c.Query("state"))
	if err != nil {
		return err
	}
	d := listPage{F: query(c, "q", "kind", "state"), Export: exportLink(c, "/cases/export.csv"), Opt: map[string][]web.Option{"kind": caseKinds, "state": caseStates}}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("cases", "Cases", d)
}

func (s *server) caseExport(c *web.Ctx) error {
	rows, err := s.svc.Cases(c.Query("q"), c.Query("kind"), c.Query("state"))
	if err != nil {
		return err
	}
	out := make([][]string, 0, len(rows))
	for _, r := range rows {
		no := ""
		if r.Serial > 0 {
			no = whole(r.Serial)
		}
		out = append(out, []string{whole(r.ID), r.CreatedAt.UTC().Format(time.RFC3339), r.KindText(), r.Product.SKU, r.Batch.Number, no, r.Text, r.Shop, r.City, r.Country, r.VerdictText(), r.Note, r.ClosedBy})
	}
	return c.CSV("cases.csv", []string{"case", "time_utc", "kind", "sku", "batch", "number", "text", "shop", "city", "country", "verdict", "note", "closed_by"}, out)
}

func (s *server) caseView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.CaseByID(id)
	if err != nil {
		return err
	}
	return c.Render("case", fmt.Sprintf("Case %d", id), v)
}

func (s *server) caseClose(c *web.Ctx, f *web.Form, id int64) (string, string, func() error) {
	verdict, note := f.Choice("verdict", "Result", verdicts, true), f.Text("note", "Note", 1000, true)
	return path("/cases/%d", id), "Case closed.", func() error { return s.svc.CloseCase(c.Actor(), id, verdict, note, f.Bool("block")) }
}

func unitPath(batch, serial int64) string { return fmt.Sprintf("/unit?batch=%d&no=%d", batch, serial) }

type unitPage struct {
	Found bool
	V     domain.UnitView
	F     *web.Form
}

func (s *server) unitView(c *web.Ctx) error {
	d := unitPage{F: query(c, "batch", "no")}
	batch, serial := queryInt(c, "batch"), queryInt(c, "no")
	if batch == 0 && serial == 0 {
		return c.Render("unit", "Look up a code", d)
	}
	var err error
	if d.V, err = s.svc.UnitAt(batch, serial); err != nil {
		return err
	}
	d.Found = true
	return c.Render("unit", d.V.Name(), d)
}

func (s *server) unitFind(c *web.Ctx) error {
	batch, serial, err := s.svc.Find(c.Form().Get("code"))
	if err != nil {
		return err
	}
	return c.Redirect(unitPath(batch, serial), "ok", "")
}

func (s *server) unitBlock(c *web.Ctx) error {
	f := c.Form()
	batch, serial := f.Int("batch", "Batch", 1, 1<<40, true), f.Int("no", "Number", 1, 1<<40, true)
	reason, message := "", "The code can be used again."
	if f.Get("to") != "free" {
		reason, message = f.Text("reason", "Reason", 200, true), "The code is blocked."
	}
	if err := formFault(f); err != nil {
		return err
	}
	if err := s.svc.Block(c.Actor(), batch, serial, reason); err != nil {
		return err
	}
	return c.Redirect(unitPath(batch, serial), "ok", message)
}

type apiCase struct {
	ID      int64     `json:"id"`
	Kind    string    `json:"kind"`
	SKU     string    `json:"sku"`
	Batch   string    `json:"batch"`
	Serial  int64     `json:"number"`
	Text    string    `json:"text"`
	Shop    string    `json:"shop"`
	City    string    `json:"city"`
	Country string    `json:"country"`
	Open    bool      `json:"open"`
	Verdict string    `json:"verdict"`
	At      time.Time `json:"created_at"`
}

func (s *server) apiCases(c *web.Ctx) error {
	rows, err := s.svc.Cases(c.Query("q"), c.Query("kind"), c.Query("state"))
	if err != nil {
		return err
	}
	rows, pager := web.Paginate(c, rows, 200)
	out := make([]apiCase, 0, len(rows))
	for _, r := range rows {
		out = append(out, apiCase{r.ID, r.Kind, r.Product.SKU, r.Batch.Number, r.Serial, r.Text, r.Shop, r.City, r.Country, r.Open, r.Verdict, r.CreatedAt})
	}
	return c.JSON(200, map[string]any{"cases": out, "page": pager.Page, "pages": pager.Pages, "total": pager.Total})
}

type apiBatch struct {
	ID     int64  `json:"id"`
	SKU    string `json:"sku"`
	Number string `json:"number"`
	Status string `json:"status"`
	Codes  int64  `json:"codes"`
	Units  int    `json:"codes_checked"`
	Checks int64  `json:"checks"`
	Cases  int    `json:"open_cases"`
}

func (s *server) apiBatches(c *web.Ctx) error {
	rows, err := s.svc.Batches(c.Query("q"), c.Query("status"), queryInt(c, "product"))
	if err != nil {
		return err
	}
	rows, pager := web.Paginate(c, rows, 200)
	out := make([]apiBatch, 0, len(rows))
	for _, b := range rows {
		out = append(out, apiBatch{b.ID, b.Product.SKU, b.Number, b.Status, b.Count, b.Units, b.Checks, b.Cases})
	}
	return c.JSON(200, map[string]any{"batches": out, "page": pager.Page, "pages": pager.Pages, "total": pager.Total})
}

// apiRelease is called by an ERP system when a batch leaves the factory.
func (s *server) apiRelease(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.BatchByID(id)
	if err != nil {
		return err
	}
	if v.Status != domain.Draft {
		return fault.Invalid("", "Batch %s is already released.", v.Number)
	}
	if err := s.svc.SetStatus(c.Actor(), id, domain.Released, ""); err != nil {
		return err
	}
	return c.JSON(200, map[string]any{"id": id, "status": domain.Released})
}
