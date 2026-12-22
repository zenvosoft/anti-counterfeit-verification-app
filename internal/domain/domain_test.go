package domain

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/audit"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/fault"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/store"
)

func open(t *testing.T) *Service {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := New(db, audit.New(db))
	if err := db.Load(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = db.Close() })
	must(t, s.Start(ctx))
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func refused(t *testing.T, err error, want string) {
	t.Helper()
	if f, ok := fault.As(err); !ok || !strings.Contains(f.Message, want) {
		t.Fatalf("want a refusal with %q, got %v", want, err)
	}
}

// batch makes a released batch with codes.
func batch(t *testing.T, s *Service, n int64) []NewCode {
	t.Helper()
	must(t, s.SaveSettings("t", Settings{PublicURL: "https://check.example.com/", Limit: 1000, Misses: 100, Visitors: 3, LateDays: 180, KeepDays: 365}))
	must(t, s.SaveProduct("t", 0, Product{SKU: "a-1", Name: "Cream", Markets: []string{"Spain", "France"}}))
	id, err := s.SaveBatch("t", 0, Batch{ProductID: 1, Number: "l1"})
	must(t, err)
	codes, _, err := s.Generate("t", id, n)
	must(t, err)
	return codes
}

func ask(t *testing.T, s *Service, code, visitor, country, want string) Answer {
	t.Helper()
	a, err := s.Ask(Question{Code: code, Visitor: visitor, Country: country, Via: "web"})
	must(t, err)
	if a.Result != want {
		t.Fatalf("visitor %s: got %s, want %s", visitor, a.Result, want)
	}
	return a
}

func TestCodes(t *testing.T) {
	seen := map[string]bool{}
	for range 2000 {
		c, err := newCode()
		must(t, err)
		if seen[c] || !WellFormed(c) || Normalise(strings.ToLower(Print(c))) != c {
			t.Fatal("bad code", c)
		}
		seen[c] = true
	}
	c, _ := newCode()
	for i := range len(c) {
		for _, x := range alphabet {
			if byte(x) != c[i] && WellFormed(c[:i]+string(x)+c[i+1:]) {
				t.Fatalf("a wrong character at %d of %s is not found", i, c)
			}
		}
		if i > 0 && i < codeLength-1 && c[i] != c[i-1] && WellFormed(c[:i-1]+string(c[i])+string(c[i-1])+c[i+1:]) {
			t.Fatalf("a swap at %d of %s is not found", i, c)
		}
	}
	if Normalise("o1-il 0v") != "01110V" {
		t.Fatal(Normalise("o1-il 0v"))
	}
}

func TestAnswers(t *testing.T) {
	s := open(t)
	codes := batch(t, s, 2500)
	if codes[2499].Serial != 2500 || !strings.HasPrefix(codes[0].URL, "https://check.example.com/check?code=") {
		t.Fatal(codes[2499], codes[0])
	}
	ask(t, s, codes[5].Code, "a", "", Early)
	must(t, s.SetStatus("t", 1, Released, ""))
	c := codes[1200].Code
	ask(t, s, c, "a", "Spain", First)
	ask(t, s, c, "a", "Spain", Again)
	if a := ask(t, s, c, "b", "", Repeat); a.Before != 2 || a.Others != 1 || a.Serial != 1201 {
		t.Fatalf("%+v", a)
	}
	ask(t, s, c, "c", "", Repeat)
	ask(t, s, c, "d", "", Suspicious) // the fourth visitor, the limit is 3
	cases, _ := s.Cases("", CaseMany, "open")
	if len(cases) != 1 {
		t.Fatal(cases)
	}
	ask(t, s, c, "a", "", Suspicious) // everybody is warned while the case is open
	must(t, s.CloseCase("t", cases[0].ID, Harmless, "shop demonstration", false))
	ask(t, s, c, "e", "", Repeat)
	// Two countries and a sale outside the markets.
	ask(t, s, codes[7].Code, "a", "Peru", First)
	ask(t, s, codes[7].Code, "b", "Spain", Suspicious)
	if v, _ := s.UnitAt(1, 8); len(v.Cases) != 2 || v.Visitors != 2 {
		t.Fatalf("%+v", v)
	}
	// Staff see the answer without changing it.
	a, err := s.Ask(Question{Code: codes[9].Code, Staff: true})
	must(t, err)
	if a.Result != First {
		t.Fatal(a.Result)
	}
	ask(t, s, codes[9].Code, "a", "", First)
	must(t, s.Void("t", 1, 11, 20, "stolen", false))
	refused(t, s.Void("t", 1, 15, 30, "x", false), "already blocked")
	ask(t, s, codes[10].Code, "a", "", Blocked)
	ask(t, s, codes[20].Code, "a", "", First)
	must(t, s.SetStatus("t", 1, Withdraw, "Bring it back."))
	if a := ask(t, s, codes[20].Code, "a", "", Recalled); a.Advice() != "Bring it back." {
		t.Fatal(a.Advice())
	}
	ask(t, s, "0000-0000-0000-0001", "a", "", Unknown)
}

func TestLate(t *testing.T) {
	cfg := Settings{Visitors: 5, LateDays: 180}
	now := time.Now()
	u := Unit{Visitors: 2, FirstAt: now.AddDate(0, 0, -200)}
	if suspicion(cfg, Product{}, u, true, "", now)[CaseLate] == "" {
		t.Fatal("200 days are late")
	}
	if len(suspicion(cfg, Product{}, u, false, "", now)) != 0 {
		t.Fatal("the same visitor is never late")
	}
	u.BaseAt = now.AddDate(0, 0, -10)
	if len(suspicion(cfg, Product{}, u, true, "", now)) != 0 {
		t.Fatal("the count starts again after a harmless case")
	}
}

func TestLimits(t *testing.T) {
	now := time.Now()
	l := newLimiter(func() time.Time { return now })
	for range 3 {
		must(t, l.enter("a", 3, 10))
	}
	var lim *Limited
	if err := l.enter("a", 3, 10); !errors.As(err, &lim) || lim.Wait != time.Hour {
		t.Fatal(err)
	}
	must(t, l.enter("b", 3, 10))
	now = now.Add(time.Hour)
	must(t, l.enter("a", 3, 10))
	l.miss("a")
	l.miss("a")
	if l.enter("a", 100, 2) == nil {
		t.Fatal("two unknown codes are the limit")
	}
}

func TestImport(t *testing.T) {
	s := open(t)
	batch(t, s, 1)
	in := func(text string) error { _, err := s.Import("t", 1, text); return err }
	refused(t, in("code\nSHORT1"), "Line 2")
	refused(t, in("AAAA000001\nBBBB777777\nAAAA000002"), "lines 1 and 3")
	refused(t, in("QX7M2KP94T\nqx7m-2kp9-4t"), "same code")
	must(t, in("\ufeffcode;x\r\nQX7M2KP94T;1\r\nB6RN8DWE3H;2\r\n"))
	refused(t, in("QX7M2KP94T"), "already registered")
	if b, serial, err := s.Find("qx7m 2kp9 4t"); err != nil || b != 1 || serial != 2 {
		t.Fatal(b, serial, err)
	}
	must(t, s.SetStatus("t", 1, Released, ""))
	refused(t, in("ZZ7M2KP94T"), "Batch L1 is released")
}

func TestPurge(t *testing.T) {
	s := open(t)
	codes := batch(t, s, 1)
	must(t, s.SetStatus("t", 1, Released, ""))
	ask(t, s, codes[0].Code, "a", "", First)
	must(t, s.Purge(time.Now().AddDate(2, 0, 0)))
	v, err := s.UnitAt(1, 1)
	must(t, err)
	if len(v.Log) != 0 || len(v.Tags) != 0 || v.Checks != 1 {
		t.Fatalf("%+v", v)
	}
	ask(t, s, codes[0].Code, "a", "", Repeat)
}
