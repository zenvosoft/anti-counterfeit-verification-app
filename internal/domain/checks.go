package domain

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/fault"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/store"
)

const (
	maxTags     = 500  // visitor marks kept for one code
	maxPerUnit  = 2000 // checks listed for one code; later ones are only counted
	maxMisses   = 2000 // unknown codes stored in an hour, from all visitors
	maxReports  = 5    // reports of one visitor in an hour
	maxVisitors = 100_000
)

// Limited is returned when a visitor asks too often.
type Limited struct{ Wait time.Duration }

func (l *Limited) Error() string {
	return fmt.Sprintf("Too many attempts. Try again in %d minutes.", int(l.Wait.Minutes())+1)
}

type window struct {
	from    time.Time
	checks  int64
	misses  int64
	reports int64
}

// limiter counts the attempts of each visitor in windows of one hour. It lives
// in memory: nothing about it is written to disk.
type limiter struct {
	mu      sync.Mutex
	now     func() time.Time
	seen    map[string]*window
	all     window // unknown codes of all visitors
	refused int64  // since the start of the application
}

func newLimiter(now func() time.Time) *limiter {
	return &limiter{now: now, seen: map[string]*window{}}
}

func (l *limiter) get(visitor string) *window {
	now := l.now()
	w := l.seen[visitor]
	if w == nil || now.Sub(w.from) >= time.Hour {
		if w == nil && len(l.seen) >= maxVisitors {
			for k, x := range l.seen {
				if now.Sub(x.from) >= time.Hour {
					delete(l.seen, k)
				}
			}
			if len(l.seen) >= maxVisitors {
				// Too many addresses at once: newcomers share one count.
				visitor = "crowd"
				if w = l.seen[visitor]; w != nil && now.Sub(w.from) < time.Hour {
					return w
				}
			}
		}
		w = &window{from: now}
		l.seen[visitor] = w
	}
	return w
}

// enter counts an attempt, or refuses it.
func (l *limiter) enter(visitor string, checks, misses int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.get(visitor)
	if w.checks >= checks || w.misses >= misses {
		l.refused++
		return &Limited{Wait: time.Hour - l.now().Sub(w.from)}
	}
	w.checks++
	return nil
}

// miss counts an unknown code and reports whether it should be stored.
func (l *limiter) miss(visitor string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.get(visitor).misses++
	if now := l.now(); now.Sub(l.all.from) >= time.Hour {
		l.all = window{from: now}
	}
	l.all.misses++
	return l.all.misses <= maxMisses
}

func (l *limiter) report(visitor string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.get(visitor)
	if w.reports >= maxReports {
		l.refused++
		return &Limited{Wait: time.Hour - l.now().Sub(w.from)}
	}
	w.reports++
	return nil
}

// Refused is the number of attempts turned away since the start.
func (s *Service) Refused() int64 {
	s.limiter.mu.Lock()
	defer s.limiter.mu.Unlock()
	return s.limiter.refused
}

// tag marks a visitor of one code. The same visitor has another mark on every
// code, so the marks do not show what else somebody checked.
func (s *Service) tag(r ref, visitor string) string {
	m := hmac.New(sha256.New, s.key)
	fmt.Fprintf(m, "%d:%d:%s", r.batch, r.serial, visitor)
	return base64.RawStdEncoding.EncodeToString(m.Sum(nil)[:12])
}

// Question is what a buyer asks.
type Question struct {
	Code    string
	Country string
	Visitor string // network address, or the mark that another website sends
	Via     string
	Staff   bool // answered without counting it
}

// Answer is the result of a check.
type Answer struct {
	Result  string
	Product Product
	Batch   Batch
	Serial  int64
	Before  int64     // checks before this one
	Others  int64     // different visitors, without this one
	FirstAt time.Time // the first check
	Reason  string    // why the code is blocked
	Formed  bool      // an unknown code with a correct check character
	Staff   bool
	Contact string
}

// Known reports whether the code was issued.
func (a Answer) Known() bool { return a.Result != Unknown }

// Expired reports whether a known product is past its date.
func (a Answer) Expired() bool { return a.Known() && a.Batch.Expired() }

// Kind is the colour of the answer.
func (a Answer) Kind() string {
	switch a.Result {
	case First, Again:
		return "good"
	case Repeat:
		return "warn"
	}
	return "bad"
}

// Headline says what is known about the code. It never says that the product
// in the buyer's hand is genuine, because nobody can see that from a code.
func (a Answer) Headline() string {
	switch a.Result {
	case First:
		return "This code is ours, and nobody has checked it before."
	case Again:
		return "This code is ours. Your connection has checked it before."
	case Repeat:
		return "This code is ours, but it has been checked before."
	case Suspicious:
		return "Be careful: this code may have been copied."
	case Early:
		return "Be careful: products with this code are not on sale yet."
	case Blocked:
		return "Do not use this product: its code has been blocked."
	case Recalled:
		return "This batch has been recalled."
	}
	return "We do not know this code."
}

// Advice says what the buyer should do.
func (a Answer) Advice() string {
	switch a.Result {
	case First:
		return "This is a good sign, but not a proof: the first copy of a code looks the same. Compare the product with the description below."
	case Again:
		return "Compare the product with the description below. If you did not check it before, tell us."
	case Repeat:
		return "If you or the shop checked it, that explains it. If the pack was sealed and nobody should have seen the code, it may be a copy. Compare the product with the description below."
	case Suspicious:
		return "The code was checked more often, or at more places, than one product should be. One of these products is genuine, the others are not. Do not use yours before you are sure, and tell us where you bought it."
	case Early:
		return "The code may come from stolen or copied labels. Do not use the product, and tell us where you bought it."
	case Blocked:
		return "Keep the product and the receipt, and tell us where you bought it."
	case Recalled:
		return a.Batch.Notice
	}
	return "Compare every character with the label. If the code is typed correctly, the product may be a counterfeit: do not use it, and tell us where you bought it."
}

// suspicion collects the signs that a code was copied.
func suspicion(cfg Settings, p Product, u Unit, newVisitor bool, country string, now time.Time) map[string]string {
	out := map[string]string{}
	since := u.FirstAt
	if u.BaseAt.After(since) {
		since = u.BaseAt
	}
	if n := u.Visitors - u.Base; n > cfg.Visitors {
		out[CaseMany] = fmt.Sprintf("%d different visitors, the limit is %d", n, cfg.Visitors)
	}
	if days := int64(now.Sub(since).Hours() / 24); newVisitor && u.Visitors > 1 && cfg.LateDays > 0 && days > cfg.LateDays {
		out[CaseLate] = fmt.Sprintf("another visitor %d days after the first check", days)
	}
	if len(u.Countries) > 1 {
		out[CaseCountries] = "bought in " + strings.Join(u.Countries, " and ")
	}
	if country != "" && len(p.Markets) > 0 && !slices.Contains(p.Markets, country) {
		out[CaseMarket] = "bought in " + country + ", sold in " + strings.Join(p.Markets, ", ")
	}
	return out
}

// copied reports whether the signs mean that the code itself exists twice. A
// sale outside the markets is a matter for the brand, not for the buyer.
func copied(kind string) bool {
	return kind == CaseMany || kind == CaseLate || kind == CaseCountries
}

// Ask answers a check and records it, unless a member of staff asks.
func (s *Service) Ask(q Question) (a Answer, err error) {
	code := Normalise(q.Code)
	if code == "" {
		return a, fault.Invalid("code", "Enter the code from the label.")
	}
	if len(q.Code) > 100 {
		return a, fault.Invalid("code", "This is not a product code.")
	}
	cfg, err := s.Settings()
	if err != nil {
		return a, err
	}
	if !q.Staff {
		if err := s.limiter.enter(q.Visitor, cfg.Limit, cfg.Misses); err != nil {
			return a, err
		}
	}
	a.Staff, a.Contact = q.Staff, cfg.Contact
	r, known := s.index.find(hashOf(code))
	if !known {
		a.Result, a.Formed = Unknown, WellFormed(code)
		if q.Staff || !s.limiter.miss(q.Visitor) {
			return a, nil
		}
		return a, s.db.Update(func(tx *store.Tx) error {
			return s.checks.Insert(tx, &Check{Result: Unknown, Country: q.Country, Via: q.Via, Hint: code[:min(4, len(code))], Formed: a.Formed})
		})
	}
	a.Serial = r.serial
	if q.Staff {
		err = s.db.View(func(tx *store.Tx) error { return s.answer(tx, &a, r, q, cfg, false) })
		return a, err
	}
	err = s.db.Update(func(tx *store.Tx) error { return s.answer(tx, &a, r, q, cfg, true) })
	return a, err
}

// answer fills in the result. With record set it also counts the check and opens cases.
func (s *Service) answer(tx *store.Tx, a *Answer, r ref, q Question, cfg Settings, record bool) (err error) {
	if a.Batch, err = s.batches.Get(tx, r.batch); err != nil {
		return err
	}
	if a.Product, err = s.products.Get(tx, a.Batch.ProductID); err != nil {
		return err
	}
	now := time.Now().UTC()
	u := s.unitOf(tx, r)
	a.Before, a.FirstAt = u.Checks, u.FirstAt
	known, fresh := false, false
	if record {
		tag := s.tag(r, q.Visitor)
		known = slices.Contains(u.Tags, tag)
		fresh = !known
		if u.Checks == 0 {
			u.FirstAt = now
		}
		u.Checks++
		u.LastAt = now
		if fresh {
			u.Visitors++
			if len(u.Tags) < maxTags {
				u.Tags = append(slices.Clone(u.Tags), tag)
			}
		}
		if q.Country != "" && !slices.Contains(u.Countries, q.Country) && len(u.Countries) < 20 {
			u.Countries = append(slices.Clone(u.Countries), q.Country)
		}
	}
	a.Others = u.Visitors
	if record {
		a.Others--
	}
	signs := suspicion(cfg, a.Product, u, fresh, q.Country, now)
	copies := s.cases.Count(tx, func(c Case) bool { return c.Open && copied(c.Kind) && c.BatchID == r.batch && c.Serial == r.serial }) > 0
	for kind := range signs {
		copies = copies || copied(kind)
	}
	if a.Reason = a.Batch.Void(r.serial); u.Reason != "" {
		a.Reason = u.Reason
	}
	switch {
	case a.Reason != "":
		a.Result = Blocked
	case a.Batch.Status == Withdraw:
		a.Result = Recalled
	case a.Batch.Status == Draft:
		a.Result = Early
		signs = map[string]string{CaseEarly: "checked while the batch was not released"}
	case copies:
		a.Result = Suspicious
	case a.Before == 0:
		a.Result = First
	case known && a.Others == 0:
		a.Result = Again
	default:
		a.Result = Repeat
	}
	if !record {
		return nil
	}
	if err := s.putUnit(tx, &u); err != nil {
		return err
	}
	if u.Checks <= maxPerUnit {
		if err := s.checks.Insert(tx, &Check{BatchID: r.batch, Serial: r.serial, Result: a.Result, Country: q.Country, Via: q.Via}); err != nil {
			return err
		}
	}
	if a.Result == Blocked || a.Result == Recalled {
		return nil
	}
	for _, kind := range []string{CaseEarly, CaseMany, CaseLate, CaseCountries, CaseMarket} {
		if signs[kind] == "" {
			continue
		}
		if err := s.openCase(tx, Case{Kind: kind, BatchID: r.batch, Serial: r.serial, Text: signs[kind], Country: q.Country}); err != nil {
			return err
		}
	}
	return nil
}

// openCase opens a case unless the same one is open.
func (s *Service) openCase(tx *store.Tx, c Case) error {
	if _, dup := s.cases.First(tx, func(x Case) bool {
		return x.Open && x.Kind == c.Kind && x.Kind != CaseReport && x.BatchID == c.BatchID && x.Serial == c.Serial
	}); dup {
		return nil
	}
	c.Open = true
	if err := s.cases.Insert(tx, &c); err != nil {
		return err
	}
	return s.audit.Add(tx, "public check", "opened", "case", c.ID, c.KindText()+": "+c.Text)
}

// unitOf returns the record of a code, or an empty one when there is none.
func (s *Service) unitOf(tx *store.Tx, r ref) Unit {
	if id := s.index.unit(r.batch, r.serial); id != 0 {
		if u, err := s.units.Get(tx, id); err == nil {
			return u
		}
	}
	return Unit{BatchID: r.batch, Serial: r.serial}
}

func (s *Service) putUnit(tx *store.Tx, u *Unit) error {
	if u.ID != 0 {
		return s.units.Update(tx, u)
	}
	if err := s.units.Insert(tx, u); err != nil {
		return err
	}
	s.index.setUnit(u.BatchID, u.Serial, u.ID)
	return nil
}

// Report is what a buyer tells about a suspicious product.
type Report struct {
	Code    string
	Shop    string
	City    string
	Country string
	Contact string
	Text    string
	Visitor string
}

// Tell records the report of a buyer as a case.
func (s *Service) Tell(in Report) error {
	if in.Shop == "" && in.Text == "" {
		return fault.Invalid("shop", "Tell us where you bought the product, or what is wrong with it.")
	}
	if err := s.limiter.report(in.Visitor); err != nil {
		return err
	}
	c := Case{Kind: CaseReport, Text: in.Text, Shop: in.Shop, City: in.City, Country: in.Country, Contact: in.Contact}
	code := Normalise(in.Code)
	if r, known := s.index.find(hashOf(code)); known {
		c.BatchID, c.Serial = r.batch, r.serial
	} else {
		c.Typed = code[:min(len(code), maxImport)]
	}
	return s.db.Update(func(tx *store.Tx) error { return s.openCase(tx, c) })
}
