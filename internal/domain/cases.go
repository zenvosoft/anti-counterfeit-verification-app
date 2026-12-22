package domain

import (
	"fmt"
	"time"

	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/audit"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/fault"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/store"
)

// UnitView is everything about one code.
type UnitView struct {
	UnitRow
	Log     []Check
	Cases   []Case
	History []audit.Entry
}

func (s *Service) unitRow(tx *store.Tx, r ref) (UnitRow, error) {
	b, err := s.batches.Get(tx, r.batch)
	if err != nil {
		return UnitRow{}, err
	}
	if r.serial < 1 || r.serial > b.Count {
		return UnitRow{}, store.ErrNotFound
	}
	p, err := s.products.Get(tx, b.ProductID)
	return UnitRow{Unit: s.unitOf(tx, r), Batch: b, Product: p, Void: b.Void(r.serial)}, err
}

// UnitAt returns the code with a number of a batch.
func (s *Service) UnitAt(batch, serial int64) (v UnitView, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		if v.UnitRow, err = s.unitRow(tx, ref{batch, serial}); err != nil {
			return err
		}
		v.Log = newest(s.checks.List(tx, func(c Check) bool { return c.Serial == serial && c.BatchID == batch }), func(c Check) int64 { return c.ID })
		v.Log = v.Log[:min(len(v.Log), 100)]
		v.Cases = newest(s.cases.List(tx, func(c Case) bool { return c.Serial == serial && c.BatchID == batch }), func(c Case) int64 { return c.ID })
		if v.ID != 0 {
			v.History = s.audit.For(tx, "code", v.ID)
		}
		return nil
	})
	return v, err
}

// Find returns the batch and the number of a code, for staff.
func (s *Service) Find(code string) (batch, serial int64, err error) {
	r, known := s.index.find(hashOf(Normalise(code)))
	if !known {
		return 0, 0, fault.Invalid("code", "We did not issue this code.")
	}
	return r.batch, r.serial, nil
}

// Block takes one code out of use, or gives it free again with an empty reason.
func (s *Service) Block(actor string, batch, serial int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		r, err := s.unitRow(tx, ref{batch, serial})
		if err != nil {
			return err
		}
		return s.block(tx, actor, r.Unit, reason)
	})
}

func (s *Service) block(tx *store.Tx, actor string, u Unit, reason string) error {
	if u.Reason == reason {
		if reason == "" {
			return fault.Invalid("", "This code is not blocked by itself. Look at the ranges of its batch.")
		}
		return nil
	}
	u.Reason = reason
	if err := s.putUnit(tx, &u); err != nil {
		return err
	}
	action := "blocked"
	if reason == "" {
		action = "unblocked"
	}
	return s.audit.Add(tx, actor, action, "code", u.ID, reason)
}

// CaseRow is a case with its product.
type CaseRow struct {
	Case
	Batch   Batch
	Product Product
}

func (s *Service) caseRow(tx *store.Tx, c Case) (r CaseRow, err error) {
	r.Case = c
	if c.BatchID == 0 {
		return r, nil
	}
	if r.Batch, err = s.batches.Get(tx, c.BatchID); err != nil {
		return r, err
	}
	r.Product, err = s.products.Get(tx, r.Batch.ProductID)
	return r, err
}

// Cases lists cases, newest first. state is open, closed or all.
func (s *Service) Cases(q, kind, state string) (out []CaseRow, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		for _, c := range s.cases.List(tx, func(c Case) bool {
			return (kind == "" || c.Kind == kind) && (state == "all" || c.Open == (state != "closed"))
		}) {
			r, err := s.caseRow(tx, c)
			if err != nil {
				return err
			}
			if has(fmt.Sprintf("%s %s %s %s %s %s %s", c.Text, c.Shop, c.City, c.Country, c.Note, r.Batch.Number, r.Product.Label()), q) {
				out = append(out, r)
			}
		}
		return nil
	})
	return newest(out, func(c CaseRow) int64 { return c.ID }), err
}

// CaseView is a case with the code it is about.
type CaseView struct {
	CaseRow
	Unit    UnitRow
	Similar []CaseRow // other cases with the same shop or the same code
	History []audit.Entry
}

// CaseByID returns one case.
func (s *Service) CaseByID(id int64) (v CaseView, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		c, err := s.cases.Get(tx, id)
		if err != nil {
			return err
		}
		if v.CaseRow, err = s.caseRow(tx, c); err != nil {
			return err
		}
		if c.BatchID != 0 {
			if v.Unit, err = s.unitRow(tx, ref{c.BatchID, c.Serial}); err != nil {
				return err
			}
		}
		for _, x := range s.cases.List(tx, func(x Case) bool {
			sameCode := c.BatchID != 0 && x.BatchID == c.BatchID && x.Serial == c.Serial || c.Typed != "" && x.Typed == c.Typed
			sameShop := len(c.Shop) > 2 && has(x.Shop, c.Shop) && (c.City == "" || has(x.City, c.City))
			return x.ID != id && (sameCode || sameShop)
		}) {
			r, err := s.caseRow(tx, x)
			if err != nil {
				return err
			}
			v.Similar = append(v.Similar, r)
		}
		v.Similar = newest(v.Similar, func(c CaseRow) int64 { return c.ID })
		v.Similar = v.Similar[:min(len(v.Similar), 20)]
		v.History = s.audit.For(tx, "case", id)
		return nil
	})
	return v, err
}

// CloseCase ends a case. A counterfeit blocks the code when block is set. A
// harmless one starts the counting for the code again.
func (s *Service) CloseCase(actor string, id int64, verdict, note string, blockCode bool) error {
	return s.db.Update(func(tx *store.Tx) error {
		c, err := s.cases.Get(tx, id)
		if err != nil {
			return err
		}
		if !c.Open {
			return fault.Invalid("", "This case is closed already.")
		}
		if verdict != Counterfeit && verdict != Harmless && verdict != Unclear {
			return fault.Invalid("verdict", "Choose what was found.")
		}
		if blockCode && (verdict != Counterfeit || c.BatchID == 0) {
			return fault.Invalid("block", "Only a code of ours that was found on a counterfeit can be blocked.")
		}
		now := time.Now().UTC()
		if c.BatchID != 0 {
			u := s.unitOf(tx, ref{c.BatchID, c.Serial})
			if blockCode {
				if err := s.block(tx, actor, u, fmt.Sprintf("Found on a counterfeit, case %d", id)); err != nil {
					return err
				}
			}
			if verdict == Harmless && c.Kind != CaseReport && u.ID != 0 {
				u.Base, u.BaseAt, u.Countries = u.Visitors, now, nil
				if err := s.units.Update(tx, &u); err != nil {
					return err
				}
			}
		}
		// A harmless verdict settles every sign of this code, not only this one.
		list := []Case{c}
		if verdict == Harmless && c.Kind != CaseReport {
			list = append(list, s.cases.List(tx, func(x Case) bool {
				return x.ID != id && x.Open && copied(x.Kind) && x.BatchID == c.BatchID && x.Serial == c.Serial
			})...)
		}
		for _, x := range list {
			x.Open, x.Verdict, x.Note, x.ClosedBy, x.ClosedAt = false, verdict, note, actor, now
			if err := s.cases.Update(tx, &x); err != nil {
				return err
			}
			if err := s.audit.Add(tx, actor, "closed", "case", x.ID, x.VerdictText()+": "+note); err != nil {
				return err
			}
		}
		return nil
	})
}
