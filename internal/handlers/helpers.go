package handlers

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	"zenvosoft.com/anti-counterfeit-verification-app/internal/domain"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/fault"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/web"
)

// editPage is the data of an add or edit page. Opt holds the choices by name.
type editPage struct {
	F      *web.Form
	Title  string
	Action string
	Back   string
	New    bool
	Opt    map[string][]web.Option
	X      any
}

// submit saves a valid form and shows an invalid one again with its messages.
// save returns the page to go to and the message to show there.
func submit(c *web.Ctx, page string, d editPage, save func() (to, message string, err error)) error {
	if d.F.OK() {
		to, message, err := save()
		if err == nil {
			return c.Redirect(to, "ok", message)
		}
		if !d.F.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid(page, d.Title, d)
}

// step reads the fields of a small form without its own page and returns what to
// do, where to go afterwards and what to say.
type step func(c *web.Ctx, f *web.Form, id int64) (to, message string, run func() error)

// act turns a step into a handler. A refusal is shown on the page the form came from.
func act(st step) web.Handler {
	return func(c *web.Ctx) error {
		id, err := c.PathID()
		if err != nil {
			return err
		}
		f := c.Form()
		to, message, run := st(c, f, id)
		if err := formFault(f); err != nil {
			return err
		}
		if err := run(); err != nil {
			return err
		}
		return c.Redirect(to, "ok", message)
	}
}

func formFault(f *web.Form) error {
	if f.OK() {
		return nil
	}
	messages := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		messages = append(messages, m)
	}
	sort.Strings(messages)
	return fault.Invalid("", "%s", messages[0])
}

// query returns a form that shows the filters of the address again.
func query(c *web.Ctx, names ...string) *web.Form {
	m := map[string]string{}
	for _, n := range names {
		m[n] = c.Query(n)
	}
	return web.NewForm(m)
}

func queryDate(c *web.Ctx, name string) time.Time {
	t, err := time.ParseInLocation("2006-01-02", c.Query(name), time.Local)
	if err != nil {
		return time.Time{}
	}
	return t
}

// period reads from and to as inclusive dates, by default the last 30 days.
func period(c *web.Ctx) (from, to time.Time) {
	if to = queryDate(c, "to"); to.IsZero() {
		to = domain.Today()
	}
	if from = queryDate(c, "from"); from.IsZero() || from.After(to) {
		from = to.AddDate(0, 0, -29)
	}
	return from, to
}

func exportLink(c *web.Ctx, path string) string {
	if c.R.URL.RawQuery == "" {
		return path
	}
	return path + "?" + c.R.URL.RawQuery
}

func whole(n int64) string { return strconv.FormatInt(n, 10) }

func path(format string, id int64) string { return fmt.Sprintf(format, id) }
