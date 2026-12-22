package domain

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/audit"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/fault"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/store"
)

// ProductRow is a product with its numbers.
type ProductRow struct {
	Product
	Batches int
	Codes   int64
	Checks  int64
}

// Products lists products by article number.
func (s *Service) Products(q string, activeOnly bool) (out []ProductRow, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		batches := map[int64][]Batch{}
		for _, b := range s.batches.List(tx, every[Batch]) {
			batches[b.ProductID] = append(batches[b.ProductID], b)
		}
		checks := map[int64]int64{}
		for _, u := range s.units.List(tx, every[Unit]) {
			checks[u.BatchID] += u.Checks
		}
		for _, p := range s.products.List(tx, func(p Product) bool { return (p.Active || !activeOnly) && has(p.Label()+" "+p.Brand, q) }) {
			r := ProductRow{Product: p, Batches: len(batches[p.ID])}
			for _, b := range batches[p.ID] {
				r.Codes += b.Count
				r.Checks += checks[b.ID]
			}
			out = append(out, r)
		}
		return nil
	})
	sort.SliceStable(out, func(a, b int) bool { return out[a].SKU < out[b].SKU })
	return out, err
}

// ProductByID returns one product.
func (s *Service) ProductByID(id int64) (p Product, err error) {
	err = s.db.View(func(tx *store.Tx) error { p, err = s.products.Get(tx, id); return err })
	return p, err
}

// SaveProduct adds a product (id 0) or changes one.
func (s *Service) SaveProduct(actor string, id int64, in Product) error {
	in.SKU = strings.ToUpper(in.SKU)
	sort.Strings(in.Markets)
	in.Markets = slices.Compact(in.Markets)
	return s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.products.First(tx, func(p Product) bool { return p.SKU == in.SKU && p.ID != id }); dup {
			return fault.Invalid("sku", "Product %s exists already.", in.SKU)
		}
		detail := in.Label()
		if len(in.Markets) > 0 {
			detail += ", sold in " + strings.Join(in.Markets, ", ")
		}
		if id == 0 {
			in.Active = true
			if err := s.products.Insert(tx, &in); err != nil {
				return err
			}
			return s.audit.Add(tx, actor, "created", "product", in.ID, detail)
		}
		old, err := s.products.Get(tx, id)
		if err != nil {
			return err
		}
		in.Meta = old.Meta
		if err := s.products.Update(tx, &in); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "updated", "product", id, detail)
	})
}

// Markets lists every country in which something is sold, for the check page.
func (s *Service) Markets() (out []string, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		for _, p := range s.products.List(tx, func(p Product) bool { return p.Active }) {
			out = append(out, p.Markets...)
		}
		return nil
	})
	sort.Strings(out)
	return slices.Compact(out), err
}

// BatchRow is a batch with its product and numbers.
type BatchRow struct {
	Batch
	Product Product
	Units   int   // codes checked at least once
	Checks  int64 // all checks
	Cases   int   // open cases
}

// CheckedPct is the share of the codes that somebody checked.
func (b BatchRow) CheckedPct() float64 {
	if b.Count == 0 {
		return 0
	}
	return float64(b.Units) / float64(b.Count) * 100
}

func (s *Service) batchRow(tx *store.Tx, b Batch) (BatchRow, error) {
	r := BatchRow{Batch: b}
	var err error
	if r.Product, err = s.products.Get(tx, b.ProductID); err != nil {
		return r, err
	}
	for _, u := range s.units.List(tx, func(u Unit) bool { return u.BatchID == b.ID && u.Checks > 0 }) {
		r.Units++
		r.Checks += u.Checks
	}
	r.Cases = s.cases.Count(tx, func(c Case) bool { return c.Open && c.BatchID == b.ID })
	return r, nil
}

// Batches lists batches, newest first.
func (s *Service) Batches(q, status string, productID int64) (out []BatchRow, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		for _, b := range s.batches.List(tx, func(b Batch) bool {
			return (status == "" || b.Status == status) && (productID == 0 || b.ProductID == productID)
		}) {
			r, err := s.batchRow(tx, b)
			if err != nil {
				return err
			}
			if has(b.Number+" "+r.Product.Label(), q) {
				out = append(out, r)
			}
		}
		return nil
	})
	return newest(out, func(b BatchRow) int64 { return b.ID }), err
}

// UnitRow is a checked or blocked code with its batch.
type UnitRow struct {
	Unit
	Batch   Batch
	Product Product
	Void    string
}

// Name is the number of the code. It is not secret.
func (u UnitRow) Name() string { return fmt.Sprintf("%s no. %d", u.Batch.Number, u.Serial) }

// BlockedFor is the reason why the code must not be used.
func (u UnitRow) BlockedFor() string {
	if u.Reason != "" {
		return u.Reason
	}
	return u.Void
}

// BatchView is everything about one batch.
type BatchView struct {
	BatchRow
	Top     []UnitRow // the codes with the most visitors
	History []audit.Entry
}

// BatchByID returns one batch.
func (s *Service) BatchByID(id int64) (v BatchView, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		b, err := s.batches.Get(tx, id)
		if err != nil {
			return err
		}
		if v.BatchRow, err = s.batchRow(tx, b); err != nil {
			return err
		}
		for _, u := range s.units.List(tx, func(u Unit) bool { return u.BatchID == id }) {
			v.Top = append(v.Top, UnitRow{Unit: u, Batch: b, Product: v.Product, Void: b.Void(u.Serial)})
		}
		sort.SliceStable(v.Top, func(a, b int) bool { return v.Top[a].Visitors > v.Top[b].Visitors })
		v.Top = v.Top[:min(len(v.Top), 20)]
		v.History = s.audit.For(tx, "batch", id)
		return nil
	})
	return v, err
}

// SaveBatch adds a batch (id 0) or changes its number and date.
func (s *Service) SaveBatch(actor string, id int64, in Batch) (int64, error) {
	in.Number = strings.ToUpper(in.Number)
	err := s.db.Update(func(tx *store.Tx) error {
		p, err := s.products.Get(tx, in.ProductID)
		if err != nil {
			return fault.Invalid("product_id", "Choose a product.")
		}
		if _, dup := s.batches.First(tx, func(b Batch) bool { return b.ProductID == in.ProductID && b.Number == in.Number && b.ID != id }); dup {
			return fault.Invalid("number", "Batch %s of this product exists already.", in.Number)
		}
		detail := p.Label() + ", " + in.Number
		if !in.Best.IsZero() {
			detail += ", best before " + in.Best.Format("2 Jan 2006")
		}
		if id == 0 {
			if !p.Active {
				return fault.Invalid("product_id", "This product is not in use.")
			}
			b := Batch{ProductID: in.ProductID, Number: in.Number, Best: in.Best, Status: Draft}
			if err := s.batches.Insert(tx, &b); err != nil {
				return err
			}
			id = b.ID
			return s.audit.Add(tx, actor, "created", "batch", id, detail)
		}
		b, err := s.batches.Get(tx, id)
		if err != nil {
			return err
		}
		if b.ProductID != in.ProductID && b.Count > 0 {
			return fault.Invalid("product_id", "The batch has codes. Its product cannot be changed.")
		}
		b.ProductID, b.Number, b.Best = in.ProductID, in.Number, in.Best
		if err := s.batches.Update(tx, &b); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "updated", "batch", id, detail)
	})
	return id, err
}

// SetStatus releases a batch, recalls it or ends the recall.
func (s *Service) SetStatus(actor string, id int64, to, notice string) error {
	return s.db.Update(func(tx *store.Tx) error {
		b, err := s.batches.Get(tx, id)
		if err != nil {
			return err
		}
		action := ""
		switch {
		case to == Released && b.Status == Draft:
			if b.Count == 0 {
				return fault.Invalid("", "The batch has no codes yet.")
			}
			b.Status, b.ReleasedAt, action = Released, time.Now().UTC(), "released"
		case to == Withdraw && b.Status == Released:
			if notice == "" {
				return fault.Invalid("notice", "Write what buyers should do.")
			}
			b.Status, b.Notice, action = Withdraw, notice, "recalled"
		case to == Released && b.Status == Withdraw:
			b.Status, action, notice = Released, "recall ended", b.Notice
			b.Notice = ""
		default:
			return fault.Invalid("", "This is not possible: the batch is %s.", strings.ToLower(b.StatusText()))
		}
		if err := s.batches.Update(tx, &b); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, action, "batch", id, notice)
	})
}

// Void takes a range of numbers out of use, or puts the range that starts at
// from back when lift is set.
func (s *Service) Void(actor string, id, from, to int64, reason string, lift bool) error {
	return s.db.Update(func(tx *store.Tx) error {
		b, err := s.batches.Get(tx, id)
		if err != nil {
			return err
		}
		action, detail := "blocked", ""
		if lift {
			i := slices.IndexFunc(b.Voids, func(r Range) bool { return r.From == from })
			if i < 0 {
				return fault.Invalid("", "No blocked range starts at %d.", from)
			}
			action, detail = "unblocked", fmt.Sprintf("numbers %d to %d", b.Voids[i].From, b.Voids[i].To)
			b.Voids = slices.Delete(slices.Clone(b.Voids), i, i+1)
		} else {
			if from < 1 || to < from || to > b.Count {
				return fault.Invalid("from", "Enter numbers from 1 to %d, the lower one first.", b.Count)
			}
			for _, r := range b.Voids {
				if from <= r.To && to >= r.From {
					return fault.Invalid("from", "Numbers %d to %d are already blocked.", r.From, r.To)
				}
			}
			b.Voids = append(slices.Clone(b.Voids), Range{from, to, reason})
			sort.Slice(b.Voids, func(x, y int) bool { return b.Voids[x].From < b.Voids[y].From })
			detail = fmt.Sprintf("numbers %d to %d: %s", from, to, reason)
		}
		if err := s.batches.Update(tx, &b); err != nil {
			return err
		}
		return s.audit.Add(tx, actor, action, "batch", id, detail)
	})
}
