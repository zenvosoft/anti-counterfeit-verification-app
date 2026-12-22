package handlers

import (
	"errors"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/anti-counterfeit-verification-app/internal/domain"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/fault"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/web"
)

// visitor is the network address the limits count by. An IPv6 user has a whole
// /64 network, so its addresses count as one.
func (s *server) visitor(c *web.Ctx) string {
	host, _, err := net.SplitHostPort(c.R.RemoteAddr)
	if err != nil {
		host = c.R.RemoteAddr
	}
	if s.proxy {
		// The proxy adds the address it saw at the end. What stands before that
		// comes from the visitor and may be invented.
		list := strings.Split(strings.Join(c.R.Header.Values("X-Forwarded-For"), ","), ",")
		if last := strings.TrimSpace(list[len(list)-1]); net.ParseIP(last) != nil {
			host = last
		}
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.To4() == nil {
		return ip.Mask(net.CIDRMask(64, 128)).String()
	}
	return host
}

// status replaces the status code of a page.
type status struct {
	http.ResponseWriter
	code int
}

func (w status) WriteHeader(int) { w.ResponseWriter.WriteHeader(w.code) }

type checkPage struct {
	F         *web.Form
	Countries []web.Option
	Privacy   string
	Contact   string
	Answer    *domain.Answer
	Limited   string
}

func (s *server) publicPage(f *web.Form) (checkPage, error) {
	d := checkPage{F: f}
	cfg, err := s.svc.Settings()
	if err != nil {
		return d, err
	}
	d.Privacy, d.Contact = cfg.Privacy, cfg.Contact
	markets, err := s.svc.Markets()
	if len(markets) > 0 {
		markets = append(markets, domain.Elsewhere)
	}
	d.Countries = plain(markets)
	return d, err
}

// country accepts only a choice of the list, so that nobody can fill the records
// with free text.
func (d checkPage) country(text string) string {
	if slices.ContainsFunc(d.Countries, func(o web.Option) bool { return o.Value == text }) {
		return text
	}
	return ""
}

// checkForm shows the code of a scanned label. Opening the address does not
// count as a check, because previews in chat programs open addresses, too.
func (s *server) checkForm(c *web.Ctx) error {
	d, err := s.publicPage(query(c, "code"))
	if err != nil {
		return err
	}
	return c.Render("check", "Check a product", d)
}

func (s *server) check(c *web.Ctx) error {
	f := c.Form()
	d, err := s.publicPage(f)
	if err != nil {
		return err
	}
	a, err := s.svc.Ask(domain.Question{Code: f.Get("code"), Country: d.country(f.Get("country")), Visitor: s.visitor(c), Via: "web", Staff: c.Actor() != ""})
	var limited *domain.Limited
	if errors.As(err, &limited) {
		d.Limited = limited.Error()
		s.tooMany(c, limited)
		return c.Render("check", "Too many attempts", d)
	}
	if f.Absorb(err) {
		return c.RenderInvalid("check", "Check a product", d)
	}
	if err != nil {
		return err
	}
	d.Answer = &a
	return c.Render("check", "Result", d)
}

func (s *server) tooMany(c *web.Ctx, l *domain.Limited) {
	c.W.Header().Set("Retry-After", strconv.Itoa(int(l.Wait/time.Second)+1))
	c.W = status{c.W, http.StatusTooManyRequests}
}

func (s *server) reportForm(c *web.Ctx) error {
	d, err := s.publicPage(web.NewForm(nil))
	if err != nil {
		return err
	}
	return c.Render("report", "Report a product", d)
}

func (s *server) report(c *web.Ctx) error {
	f := c.Form()
	d, err := s.publicPage(f)
	if err != nil {
		return err
	}
	in := domain.Report{
		Code: f.Text("code", "Code", 100, false), Shop: f.Text("shop", "Shop", 200, false), City: f.Text("city", "City", 100, false), Country: d.country(f.Get("country")),
		Contact: f.Text("contact", "Contact", 200, false), Text: f.Text("text", "Description", 2000, false), Visitor: s.visitor(c),
	}
	// A report from the result page brings its code along and shows the form first.
	if f.Get("start") != "" {
		return c.Render("report", "Report a product", d)
	}
	if f.OK() {
		err := s.svc.Tell(in)
		var limited *domain.Limited
		if errors.As(err, &limited) {
			d.Limited = limited.Error()
			s.tooMany(c, limited)
			return c.Render("report", "Too many attempts", d)
		}
		if err == nil {
			return c.Redirect("/thanks", "ok", "")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("report", "Report a product", d)
}

func (s *server) thanks(c *web.Ctx) error {
	d, err := s.publicPage(web.NewForm(nil))
	if err != nil {
		return err
	}
	return c.Render("thanks", "Thank you", d)
}

type apiAnswer struct {
	Result   string `json:"result"`
	Known    bool   `json:"known"`
	Headline string `json:"headline"`
	Advice   string `json:"advice"`
	SKU      string `json:"sku,omitempty"`
	Product  string `json:"product,omitempty"`
	Batch    string `json:"batch,omitempty"`
	Best     string `json:"best_before,omitempty"`
	Expired  bool   `json:"expired"`
	Before   int64  `json:"checks_before"`
	Others   int64  `json:"other_visitors"`
	FirstAt  string `json:"first_check,omitempty"`
}

// apiCheck lets another website of the brand ask for its visitors.
func (s *server) apiCheck(c *web.Ctx) error {
	var in struct {
		Code    string `json:"code"`
		Country string `json:"country"`
		Visitor string `json:"visitor"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if in.Visitor == "" || len(in.Visitor) > 200 {
		return fault.Invalid("visitor", "Send the address of your visitor, or another mark that stays the same for the same visitor.")
	}
	d, err := s.publicPage(web.NewForm(nil))
	if err != nil {
		return err
	}
	a, err := s.svc.Ask(domain.Question{Code: in.Code, Country: d.country(in.Country), Visitor: "api:" + in.Visitor, Via: "api"})
	var limited *domain.Limited
	if errors.As(err, &limited) {
		s.tooMany(c, limited)
		return c.JSON(http.StatusTooManyRequests, map[string]string{"error": limited.Error()})
	}
	if err != nil {
		return err
	}
	out := apiAnswer{Result: a.Result, Known: a.Known(), Headline: a.Headline(), Advice: a.Advice(), Expired: a.Expired(), Before: a.Before, Others: a.Others}
	if a.Known() {
		out.SKU, out.Product, out.Batch, out.Best = a.Product.SKU, a.Product.Name, a.Batch.Number, web.FormatDate(a.Batch.Best)
		if !a.FirstAt.IsZero() {
			out.FirstAt = a.FirstAt.Format(time.RFC3339)
		}
	}
	return c.JSON(http.StatusOK, out)
}
