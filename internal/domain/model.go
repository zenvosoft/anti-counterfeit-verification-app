// Package domain holds the rules of a public product check: codes that nobody
// can guess, the answer a buyer gets, the signs that a code was copied, and the
// cases that follow from them. It knows nothing about HTTP.
package domain

import (
	"context"
	"crypto/rand"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/audit"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/store"
)

// Answers of a check.
const (
	First      = "first"      // known, never checked before
	Again      = "again"      // known, only this visitor checked it before
	Repeat     = "repeat"     // known, others checked it before
	Suspicious = "suspicious" // known, but the checks point to copies
	Early      = "early"      // known, but its batch has not been released
	Blocked    = "blocked"
	Recalled   = "recalled"
	Unknown    = "unknown"
)

// Batch states.
const (
	Draft    = "draft"
	Released = "released"
	Withdraw = "recalled"
)

// Kinds of cases.
const (
	CaseMany      = "many"
	CaseLate      = "late"
	CaseEarly     = "early"
	CaseMarket    = "market"
	CaseCountries = "countries"
	CaseReport    = "report"
)

// Verdicts of a case.
const (
	Counterfeit = "counterfeit"
	Harmless    = "harmless"
	Unclear     = "unclear"
)

// Elsewhere is the choice of a buyer whose country is not in the list.
const Elsewhere = "Another country"

// Settings are the limits and texts of the site. There is at most one record.
type Settings struct {
	store.Meta
	PublicURL string `json:"public_url"` // address printed into the codes
	Limit     int64  `json:"limit"`      // checks per visitor and hour
	Misses    int64  `json:"misses"`     // unknown codes per visitor and hour
	Visitors  int64  `json:"visitors"`   // more different visitors than this are suspicious
	LateDays  int64  `json:"late_days"`  // a new visitor this long after the first check is suspicious; 0 = off
	KeepDays  int64  `json:"keep_days"`  // checks are deleted after this
	Contact   string `json:"contact"`    // shown to buyers
	Privacy   string `json:"privacy"`    // shown below the form
}

// secret keys the visitor marks. There is one record.
type secret struct {
	store.Meta
	Key []byte `json:"key"`
}

// Product is what the codes are attached to.
type Product struct {
	store.Meta
	SKU      string   `json:"sku"`
	Name     string   `json:"name"`
	Brand    string   `json:"brand"`
	About    string   `json:"about"`
	Features string   `json:"features"` // what a buyer can compare on the real product
	Markets  []string `json:"markets"`  // countries where it is sold; empty = everywhere
	Active   bool     `json:"active"`
}

// Label names a product in lists.
func (p Product) Label() string { return p.SKU + " " + p.Name }

// Range is a part of a batch whose codes must not be used, such as a stolen roll.
type Range struct {
	From   int64  `json:"from"`
	To     int64  `json:"to"`
	Reason string `json:"reason"`
}

// Batch is one production batch and its codes.
type Batch struct {
	store.Meta
	ProductID  int64     `json:"product_id"`
	Number     string    `json:"number"`
	Best       time.Time `json:"best"`
	Count      int64     `json:"count"` // codes, numbered from 1
	Imported   bool      `json:"imported"`
	Status     string    `json:"status"`
	ReleasedAt time.Time `json:"released_at"`
	Notice     string    `json:"notice"` // text of the recall
	Voids      []Range   `json:"voids"`
}

// Void returns the reason when the serial number was taken out of use.
func (b Batch) Void(serial int64) string {
	for _, r := range b.Voids {
		if serial >= r.From && serial <= r.To {
			return r.Reason
		}
	}
	return ""
}

// Expired reports whether the best before date has passed.
func (b Batch) Expired() bool { return !b.Best.IsZero() && b.Best.Before(Today()) }

// StatusText is the state in words.
func (b Batch) StatusText() string {
	return map[string]string{Draft: "Not released", Released: "Released", Withdraw: "Recalled"}[b.Status]
}

// StatusKind is the colour of the state.
func (b Batch) StatusKind() string {
	return map[string]string{Draft: "warn", Released: "good", Withdraw: "bad"}[b.Status]
}

// block holds the hashes of up to blockSize codes of a batch. The codes
// themselves are never stored.
type block struct {
	store.Meta
	BatchID int64  `json:"batch_id"`
	First   int64  `json:"first"` // serial number of the first hash
	Hashes  []byte `json:"hashes"`
}

// Unit is one code that was checked or blocked. Codes nobody asked about have
// no record.
type Unit struct {
	store.Meta
	BatchID   int64     `json:"batch_id"`
	Serial    int64     `json:"serial"`
	Checks    int64     `json:"checks"`
	Visitors  int64     `json:"visitors"`
	Tags      []string  `json:"tags"` // keyed marks of the visitors
	Countries []string  `json:"countries"`
	FirstAt   time.Time `json:"first_at"`
	LastAt    time.Time `json:"last_at"`
	Reason    string    `json:"reason"` // why the code is blocked; empty = not blocked
	Base      int64     `json:"base"`   // visitors at the time a case was found harmless
	BaseAt    time.Time `json:"base_at"`
}

// Check is one question of a buyer.
type Check struct {
	store.Meta
	BatchID int64  `json:"batch_id"`
	Serial  int64  `json:"serial"`
	Result  string `json:"result"`
	Country string `json:"country"`
	Via     string `json:"via"`
	Hint    string `json:"hint"` // first characters of an unknown code
	Formed  bool   `json:"formed"`
}

var resultNames = map[string]string{
	First: "First check", Again: "Same visitor again", Repeat: "Checked before", Suspicious: "Suspicious", Early: "Not released", Blocked: "Blocked", Recalled: "Recalled", Unknown: "Unknown code",
}

// ResultText is the answer in words.
func (c Check) ResultText() string { return resultNames[c.Result] }

// ResultKind is the colour of the answer.
func (c Check) ResultKind() string { return resultKind(c.Result) }

func resultKind(r string) string {
	switch r {
	case First, Again:
		return "good"
	case Repeat:
		return "info"
	case Unknown:
		return "muted"
	}
	return "bad"
}

// Case is something for brand protection to look into.
type Case struct {
	store.Meta
	Kind     string    `json:"kind"`
	BatchID  int64     `json:"batch_id"`
	Serial   int64     `json:"serial"`
	Text     string    `json:"text"`
	Typed    string    `json:"typed"` // the code of a report, only when it is unknown
	Shop     string    `json:"shop"`
	City     string    `json:"city"`
	Country  string    `json:"country"`
	Contact  string    `json:"contact"`
	Open     bool      `json:"open"`
	Verdict  string    `json:"verdict"`
	Note     string    `json:"note"`
	ClosedBy string    `json:"closed_by"`
	ClosedAt time.Time `json:"closed_at"`
}

var caseNames = map[string]string{
	CaseMany: "Many different visitors", CaseLate: "Checked again after a long time", CaseEarly: "Checked before release",
	CaseMarket: "Outside its markets", CaseCountries: "Checked in several countries", CaseReport: "Report of a buyer",
}

// KindText is the kind in words.
func (c Case) KindText() string { return caseNames[c.Kind] }

// VerdictText is the verdict in words.
func (c Case) VerdictText() string {
	return map[string]string{Counterfeit: "Counterfeit", Harmless: "Harmless", Unclear: "Not clear"}[c.Verdict]
}

// Service gives access to the records.
type Service struct {
	db       *store.DB
	audit    *audit.Log
	settings *store.Table[Settings, *Settings]
	secrets  *store.Table[secret, *secret]
	products *store.Table[Product, *Product]
	batches  *store.Table[Batch, *Batch]
	blocks   *store.Table[block, *block]
	units    *store.Table[Unit, *Unit]
	checks   *store.Table[Check, *Check]
	cases    *store.Table[Case, *Case]

	key     []byte
	index   *index
	limiter *limiter
	minting sync.Mutex // one creation of codes at a time
}

// New registers the tables.
func New(db *store.DB, log *audit.Log) *Service {
	return &Service{
		db: db, audit: log, index: newIndex(), limiter: newLimiter(time.Now),
		settings: store.NewTable[Settings](db, "settings"),
		secrets:  store.NewTable[secret](db, "secrets"),
		products: store.NewTable[Product](db, "products"),
		batches:  store.NewTable[Batch](db, "batches"),
		blocks:   store.NewTable[block](db, "blocks"),
		units:    store.NewTable[Unit](db, "units"),
		checks:   store.NewTable[Check](db, "checks"),
		cases:    store.NewTable[Case](db, "cases"),
	}
}

// Start loads the index of the codes and deletes old checks once a day.
func (s *Service) Start(ctx context.Context) error {
	err := s.db.Update(func(tx *store.Tx) error {
		if k, found := s.secrets.First(tx, every[secret]); found {
			s.key = k.Key
			return nil
		}
		k := secret{Key: make([]byte, 32)}
		if _, err := rand.Read(k.Key); err != nil {
			return err
		}
		s.key = k.Key
		return s.secrets.Insert(tx, &k)
	})
	if err != nil {
		return err
	}
	err = s.db.View(func(tx *store.Tx) error {
		for _, b := range s.blocks.List(tx, every[block]) {
			s.index.add(b)
		}
		for _, u := range s.units.List(tx, every[Unit]) {
			s.index.setUnit(u.BatchID, u.Serial, u.ID)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := s.Purge(time.Now()); err != nil {
		return err
	}
	go func() {
		tick := time.NewTicker(24 * time.Hour)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				// A failed run is repeated on the next day and at the next start.
				_ = s.Purge(now)
			}
		}
	}()
	return nil
}

// Purge deletes what is older than the storage time: checks, the marks of
// visitors, and the contact data of closed reports.
func (s *Service) Purge(now time.Time) error {
	return s.db.Update(func(tx *store.Tx) error {
		days := s.config(tx).KeepDays
		limit := now.AddDate(0, 0, -int(days))
		n := 0
		for _, c := range s.checks.List(tx, func(c Check) bool { return c.CreatedAt.Before(limit) }) {
			if err := s.checks.Delete(tx, c.ID); err != nil {
				return err
			}
			n++
		}
		for _, u := range s.units.List(tx, func(u Unit) bool { return len(u.Tags) > 0 && u.LastAt.Before(limit) }) {
			u.Tags = nil
			if err := s.units.Update(tx, &u); err != nil {
				return err
			}
			n++
		}
		for _, c := range s.cases.List(tx, func(c Case) bool { return !c.Open && c.Contact != "" && c.ClosedAt.Before(limit) }) {
			c.Contact = ""
			if err := s.cases.Update(tx, &c); err != nil {
				return err
			}
			n++
		}
		if n == 0 {
			return nil
		}
		return s.audit.Add(tx, "system", "deleted", "old checks", 0, fmt.Sprintf("%d records older than %d days", n, days))
	})
}

// defaults apply until a manager saves the settings.
var defaults = Settings{
	Limit: 30, Misses: 8, Visitors: 5, LateDays: 180, KeepDays: 365,
	Privacy: "We store the time, the result, the country if you choose one, and a scrambled mark that tells us whether the same connection asked before. We do not store your address.",
}

func (s *Service) config(tx *store.Tx) Settings {
	if v, found := s.settings.First(tx, every[Settings]); found {
		return v
	}
	return defaults
}

// Settings returns the limits and texts.
func (s *Service) Settings() (v Settings, err error) {
	err = s.db.View(func(tx *store.Tx) error { v = s.config(tx); return nil })
	return v, err
}

// SaveSettings replaces the limits and texts.
func (s *Service) SaveSettings(actor string, in Settings) error {
	in.PublicURL = strings.TrimRight(in.PublicURL, "/")
	if err := checkURL(in.PublicURL); err != nil {
		return err
	}
	return s.db.Update(func(tx *store.Tx) error {
		old, found := s.settings.First(tx, every[Settings])
		in.Meta = old.Meta
		var err error
		if found {
			err = s.settings.Update(tx, &in)
		} else {
			err = s.settings.Insert(tx, &in)
		}
		if err != nil {
			return err
		}
		return s.audit.Add(tx, actor, "changed", "settings", in.ID, fmt.Sprintf("%d checks and %d unknown codes an hour, suspicious above %d visitors or after %d days, kept %d days, address %s",
			in.Limit, in.Misses, in.Visitors, in.LateDays, in.KeepDays, in.PublicURL))
	})
}

// Today is the start of the current day.
func Today() time.Time {
	now := time.Now()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
}

func every[T any](T) bool { return true }

// newest puts the latest record first.
func newest[T any](rows []T, id func(T) int64) []T {
	sort.SliceStable(rows, func(a, b int) bool { return id(rows[a]) > id(rows[b]) })
	return rows
}

func has(text, q string) bool { return strings.Contains(strings.ToLower(text), strings.ToLower(q)) }
