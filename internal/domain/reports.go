package domain

import (
	"sort"
	"time"

	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/store"
)

// CheckRow is a check with its product.
type CheckRow struct {
	Check
	Batch   Batch
	Product Product
}

// CheckFilter selects checks. To is exclusive.
type CheckFilter struct {
	Q       string
	Result  string
	Country string
	Product int64
	From    time.Time
	To      time.Time
}

func (f CheckFilter) in(t time.Time) bool {
	return (f.From.IsZero() || !t.Before(f.From)) && (f.To.IsZero() || t.Before(f.To))
}

func (s *Service) checkRows(tx *store.Tx, f CheckFilter) []CheckRow {
	batches, products := map[int64]Batch{}, map[int64]Product{}
	for _, b := range s.batches.List(tx, every[Batch]) {
		batches[b.ID] = b
	}
	for _, p := range s.products.List(tx, every[Product]) {
		products[p.ID] = p
	}
	var out []CheckRow
	for _, c := range s.checks.List(tx, func(c Check) bool {
		return f.in(c.CreatedAt) && (f.Result == "" || c.Result == f.Result) && has(c.Country, f.Country)
	}) {
		r := CheckRow{Check: c, Batch: batches[c.BatchID]}
		r.Product = products[r.Batch.ProductID]
		if (f.Product == 0 || r.Product.ID == f.Product) && has(r.Batch.Number+" "+r.Product.Label()+" "+c.Hint, f.Q) {
			out = append(out, r)
		}
	}
	return newest(out, func(c CheckRow) int64 { return c.ID })
}

// Checks lists checks, newest first.
func (s *Service) Checks(f CheckFilter) (out []CheckRow, err error) {
	err = s.db.View(func(tx *store.Tx) error { out = s.checkRows(tx, f); return nil })
	return out, err
}

// Stat is one line of the report.
type Stat struct {
	Key     string
	Checks  int
	First   int
	Repeat  int
	Bad     int // suspicious, not released, blocked or recalled
	Unknown int
}

// BadPct is the share of answers that warned the buyer about a known code.
func (r Stat) BadPct() float64 {
	if r.Checks == 0 {
		return 0
	}
	return float64(r.Bad) / float64(r.Checks) * 100
}

func (r *Stat) add(result string) {
	r.Checks++
	switch result {
	case First:
		r.First++
	case Again, Repeat:
		r.Repeat++
	case Unknown:
		r.Unknown++
	default:
		r.Bad++
	}
}

// Stats groups the checks of a period by product, batch, country or month.
func (s *Service) Stats(f CheckFilter, by string) (rows []Stat, total Stat, err error) {
	list, err := s.Checks(f)
	if err != nil {
		return nil, total, err
	}
	m := map[string]*Stat{}
	for _, c := range list {
		key := "Unknown codes"
		switch {
		case by == "month":
			key = c.CreatedAt.Local().Format("2006-01")
		case by == "country":
			if key = c.Country; key == "" {
				key = "Not given"
			}
		case c.BatchID != 0 && by == "batch":
			key = c.Product.SKU + ", " + c.Batch.Number
		case c.BatchID != 0:
			key = c.Product.Label()
		}
		if m[key] == nil {
			m[key] = &Stat{Key: key}
		}
		m[key].add(c.Result)
		total.add(c.Result)
	}
	for _, r := range m {
		rows = append(rows, *r)
	}
	sort.Slice(rows, func(a, b int) bool {
		if by != "month" && rows[a].Checks != rows[b].Checks {
			return rows[a].Checks > rows[b].Checks
		}
		return rows[a].Key < rows[b].Key
	})
	return rows, total, nil
}

// Day is one day of the dashboard.
type Day struct {
	Date time.Time
	Stat
}

// Dashboard is the overview.
type Dashboard struct {
	Settings Settings
	Codes    int // registered
	Today    Stat
	Week     Stat
	Days     []Day
	Cases    []CaseRow
	Open     int
	Draft    []BatchRow // with codes, not released
	Misses   int        // unknown codes with a correct check character, 7 days
	Refused  int64
	Setup    bool
}

// Overview collects the dashboard.
func (s *Service) Overview() (d Dashboard, err error) {
	today := Today()
	list, err := s.Checks(CheckFilter{From: today.AddDate(0, 0, -13)})
	if err != nil {
		return d, err
	}
	d.Codes, d.Refused = s.index.size(), s.Refused()
	for i := 13; i >= 0; i-- {
		d.Days = append(d.Days, Day{Date: today.AddDate(0, 0, -i)})
	}
	week := today.AddDate(0, 0, -6)
	for _, c := range list {
		at := c.CreatedAt.Local()
		for i := range d.Days {
			if at.Year() == d.Days[i].Date.Year() && at.YearDay() == d.Days[i].Date.YearDay() {
				d.Days[i].add(c.Result)
			}
		}
		if !at.Before(week) {
			d.Week.add(c.Result)
			if c.Result == Unknown && c.Formed {
				d.Misses++
			}
		}
		if !at.Before(today) {
			d.Today.add(c.Result)
		}
	}
	if d.Cases, err = s.Cases("", "", "open"); err != nil {
		return d, err
	}
	d.Open = len(d.Cases)
	d.Cases = d.Cases[:min(d.Open, 10)]
	drafts, err := s.Batches("", Draft, 0)
	if err != nil {
		return d, err
	}
	for _, b := range drafts {
		if b.Count > 0 {
			d.Draft = append(d.Draft, b)
		}
	}
	err = s.db.View(func(tx *store.Tx) error {
		d.Settings = s.config(tx)
		d.Setup = s.batches.Count(tx, every[Batch]) == 0 || d.Settings.PublicURL == ""
		return nil
	})
	return d, err
}
