package handlers

import (
	"fmt"
	"strings"

	"zenvosoft.com/anti-counterfeit-verification-app/internal/domain"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/web"
)

var batchStates = []web.Option{{Value: domain.Draft, Label: "Not released"}, {Value: domain.Released, Label: "Released"}, {Value: domain.Withdraw, Label: "Recalled"}}

func (s *server) batchList(c *web.Ctx) error {
	rows, err := s.svc.Batches(c.Query("q"), c.Query("status"), queryInt(c, "product"))
	if err != nil {
		return err
	}
	d := listPage{F: query(c, "q", "status", "product"), Opt: map[string][]web.Option{"status": batchStates}}
	if d.Opt["product"], err = s.productOptions(false); err != nil {
		return err
	}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("batches", "Batches and codes", d)
}

type batchPage struct {
	domain.BatchView
	URL string
	Max int
}

func (s *server) batchView(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.BatchByID(id)
	if err != nil {
		return err
	}
	cfg, err := s.svc.Settings()
	if err != nil {
		return err
	}
	return c.Render("batch", "Batch "+v.Number, batchPage{BatchView: v, URL: cfg.PublicURL, Max: domain.MaxCodes})
}

func (s *server) batchForm(f *web.Form, id int64) (editPage, error) {
	d := editPage{F: f, Title: "Add batch", Action: "/batches/new", Back: "/batches", New: true}
	if id != 0 {
		d.Title, d.Action, d.Back, d.New = "Edit batch", path("/batches/%d/edit", id), path("/batches/%d", id), false
	}
	products, err := s.productOptions(d.New)
	d.Opt = map[string][]web.Option{"product": products}
	return d, err
}

func readBatch(f *web.Form) domain.Batch {
	return domain.Batch{ProductID: f.ID("product_id", "Product", true), Number: f.Text("number", "Batch number", 40, true), Best: f.Date("best", "Date", false)}
}

func (s *server) batchNew(c *web.Ctx) error {
	d, err := s.batchForm(web.NewForm(nil), 0)
	if err != nil {
		return err
	}
	return c.Render("batch_form", d.Title, d)
}

func (s *server) batchCreate(c *web.Ctx) error {
	f := c.Form()
	in := readBatch(f)
	d, err := s.batchForm(f, 0)
	if err != nil {
		return err
	}
	return submit(c, "batch_form", d, func() (string, string, error) {
		id, err := s.svc.SaveBatch(c.Actor(), 0, in)
		return path("/batches/%d", id), "Batch added. Create its codes now.", err
	})
}

func (s *server) batchEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := s.svc.BatchByID(id)
	if err != nil {
		return err
	}
	d, err := s.batchForm(web.NewForm(map[string]string{"product_id": web.IDString(v.ProductID), "number": v.Number, "best": web.FormatDate(v.Best)}), id)
	if err != nil {
		return err
	}
	return c.Render("batch_form", d.Title, d)
}

func (s *server) batchUpdate(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	in := readBatch(f)
	d, err := s.batchForm(f, id)
	if err != nil {
		return err
	}
	return submit(c, "batch_form", d, func() (string, string, error) {
		_, err := s.svc.SaveBatch(c.Actor(), id, in)
		return path("/batches/%d", id), "Batch saved.", err
	})
}

// batchCodes creates codes and sends them as a file. This is the only time the
// codes can be seen.
func (s *server) batchCodes(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	count := f.Int("count", "Number of codes", 1, domain.MaxCodes, true)
	if err := formFault(f); err != nil {
		return err
	}
	codes, b, err := s.svc.Generate(c.Actor(), id, count)
	if err != nil {
		return err
	}
	rows := make([][]string, len(codes))
	for i, x := range codes {
		rows[i] = []string{whole(x.Serial), x.Code, x.URL}
	}
	c.W.Header().Set("Cache-Control", "no-store")
	name := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r == '-' {
			return r
		}
		return '_'
	}, b.Number)
	return c.CSV(fmt.Sprintf("codes-%s-%d.csv", name, codes[0].Serial), []string{"number", "code", "url"}, rows)
}

func (s *server) batchImport(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	raw := []byte(c.Form().Values.Get("codes"))
	if len(raw) == 0 {
		if raw, err = c.Upload("file"); err != nil {
			return err
		}
	}
	n, err := s.svc.Import(c.Actor(), id, string(raw))
	if err != nil {
		return err
	}
	return c.Redirect(path("/batches/%d", id), "ok", fmt.Sprintf("%d codes registered.", n))
}

func (s *server) batchStatus(c *web.Ctx, f *web.Form, id int64) (string, string, func() error) {
	to, notice := f.Get("to"), f.Text("notice", "Notice", 1000, false)
	message := "The batch is released."
	if to == domain.Withdraw {
		message = "The batch is recalled. Buyers see your notice from now on."
	}
	return path("/batches/%d", id), message, func() error { return s.svc.SetStatus(c.Actor(), id, to, notice) }
}

func (s *server) batchBlock(c *web.Ctx, f *web.Form, id int64) (string, string, func() error) {
	from, to, reason := f.Int("from", "First number", 1, 1<<40, true), f.Int("to", "Last number", 1, 1<<40, true), f.Text("reason", "Reason", 200, true)
	return path("/batches/%d", id), "The numbers are blocked.", func() error { return s.svc.Void(c.Actor(), id, from, to, reason, false) }
}

func (s *server) batchUnblock(c *web.Ctx, f *web.Form, id int64) (string, string, func() error) {
	from := f.Int("from", "First number", 1, 1<<40, true)
	return path("/batches/%d", id), "The numbers can be used again.", func() error { return s.svc.Void(c.Actor(), id, from, 0, "", true) }
}

func (s *server) productList(c *web.Ctx) error {
	rows, err := s.svc.Products(c.Query("q"), false)
	if err != nil {
		return err
	}
	d := listPage{F: query(c, "q")}
	d.Rows, d.Pager = web.Paginate(c, rows, 25)
	return c.Render("products", "Products", d)
}

func productForm(f *web.Form, id int64) editPage {
	if id == 0 {
		return editPage{F: f, Title: "Add product", Action: "/products/new", Back: "/products", New: true}
	}
	return editPage{F: f, Title: "Edit product", Action: path("/products/%d/edit", id), Back: "/products"}
}

func (s *server) productNew(c *web.Ctx) error {
	return c.Render("product_form", "Add product", productForm(web.NewForm(nil), 0))
}

func (s *server) productEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, err := s.svc.ProductByID(id)
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{
		"sku": p.SKU, "name": p.Name, "brand": p.Brand, "about": p.About, "features": p.Features, "markets": strings.Join(p.Markets, ", "), "active": web.Checked(p.Active),
	})
	return c.Render("product_form", "Edit product", productForm(f, id))
}

// productSave serves both the add and the edit form.
func (s *server) productSave(c *web.Ctx) error {
	var id int64
	if c.R.PathValue("id") != "" {
		var err error
		if id, err = c.PathID(); err != nil {
			return err
		}
	}
	f := c.Form()
	in := domain.Product{
		SKU: f.Text("sku", "Article number", 40, true), Name: f.Text("name", "Name", 120, true), Brand: f.Text("brand", "Brand", 80, false), About: f.Text("about", "Description", 1000, false),
		Features: f.Text("features", "Features", 2000, false), Active: f.Bool("active"),
	}
	for _, m := range strings.FieldsFunc(f.Text("markets", "Markets", 2000, false), func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
		if m = strings.TrimSpace(m); m != "" && m != domain.Elsewhere {
			in.Markets = append(in.Markets, m)
		}
	}
	return submit(c, "product_form", productForm(f, id), func() (string, string, error) {
		return "/products", "Product saved.", s.svc.SaveProduct(c.Actor(), id, in)
	})
}
