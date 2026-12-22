package domain

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"

	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/fault"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/store"
)

// alphabet has 31 characters, a prime number, so that the check character finds
// every single wrong character and every swap of two neighbours. I, L, O, U and
// V are left out because they are easily misread.
const alphabet = "0123456789ABCDEFGHJKMNPQRSTWXYZ"

const (
	codeLength = 16 // 15 random characters, about 74 bits, and the check character
	minImport  = 10 // shortest code that may be imported
	maxImport  = 40
	blockSize  = 1000
	// MaxCodes is the largest number of codes created or imported at a time.
	MaxCodes = 100_000
	// maxBatch is the largest number of codes in one batch.
	maxBatch = 1_000_000
)

type hash [16]byte

// hashOf is the stored form of a code. A plain hash is enough, because a code
// has about 74 random bits: nobody can try them all.
func hashOf(code string) hash {
	sum := sha256.Sum256([]byte("code:" + code))
	return hash(sum[:16])
}

// Normalise brings a typed code into the stored form: capitals without blanks and
// dashes, and with the letters that are misread as digits replaced.
func Normalise(text string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(text) {
		switch {
		case r == 'O':
			b.WriteByte('0')
		case r == 'I' || r == 'L':
			b.WriteByte('1')
		case r >= '0' && r <= '9' || r >= 'A' && r <= 'Z':
			b.WriteRune(r)
		}
	}
	return b.String()
}

// checkChar is the weighted sum of the characters, modulo the size of the alphabet.
func checkChar(body string) (byte, bool) {
	sum := 0
	for i := range len(body) {
		v := strings.IndexByte(alphabet, body[i])
		if v < 0 {
			return 0, false
		}
		sum += (i + 1) * v
	}
	return alphabet[sum%len(alphabet)], true
}

// WellFormed reports whether a code has the shape and the check character of a
// code made here.
func WellFormed(code string) bool {
	if len(code) != codeLength {
		return false
	}
	c, ok := checkChar(code[:codeLength-1])
	return ok && c == code[codeLength-1]
}

// newCode draws a code from the random source of the operating system.
func newCode() (string, error) {
	out := make([]byte, 0, codeLength)
	buf := make([]byte, 32)
	for len(out) < codeLength-1 {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		for _, v := range buf {
			// 248 is the largest multiple of 31 in a byte. Higher values would make
			// the first characters of the alphabet more likely.
			if v < 248 && len(out) < codeLength-1 {
				out = append(out, alphabet[int(v)%len(alphabet)])
			}
		}
	}
	c, _ := checkChar(string(out))
	return string(append(out, c)), nil
}

// Print groups a code for people: ABCD-EFGH-JKMN-PQRS.
func Print(code string) string {
	var parts []string
	for len(code) > 4 {
		parts, code = append(parts, code[:4]), code[4:]
	}
	return strings.Join(append(parts, code), "-")
}

type ref struct {
	batch  int64
	serial int64
}

// index finds a code without reading the whole table.
type index struct {
	mu    sync.RWMutex
	codes map[hash]ref
	units map[ref]int64
}

func newIndex() *index { return &index{codes: map[hash]ref{}, units: map[ref]int64{}} }

func (x *index) add(b block) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for i := 0; i+16 <= len(b.Hashes); i += 16 {
		x.codes[hash(b.Hashes[i:i+16])] = ref{b.BatchID, b.First + int64(i/16)}
	}
}

func (x *index) find(h hash) (ref, bool) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	r, ok := x.codes[h]
	return r, ok
}

func (x *index) unit(batch, serial int64) int64 {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return x.units[ref{batch, serial}]
}

func (x *index) setUnit(batch, serial, id int64) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.units[ref{batch, serial}] = id
}

func (x *index) size() int {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return len(x.codes)
}

// NewCode is a created code. It exists only in the download.
type NewCode struct {
	Serial int64
	Code   string
	URL    string
}

// Generate creates codes for a batch that has not been released. The codes are
// returned once and stored only as hashes.
func (s *Service) Generate(actor string, batchID, count int64) ([]NewCode, Batch, error) {
	if count < 1 || count > MaxCodes {
		return nil, Batch{}, fault.Invalid("count", "Create 1 to %d codes at a time.", MaxCodes)
	}
	s.minting.Lock()
	defer s.minting.Unlock()
	codes := make([]string, 0, count)
	seen := make(map[string]bool, count)
	for int64(len(codes)) < count {
		c, err := newCode()
		if err != nil {
			return nil, Batch{}, err
		}
		if _, taken := s.index.find(hashOf(c)); taken || seen[c] {
			continue
		}
		seen[c] = true
		codes = append(codes, c)
	}
	b, first, base, err := s.addCodes(actor, batchID, codes, false)
	if err != nil {
		return nil, b, err
	}
	out := make([]NewCode, len(codes))
	for i, c := range codes {
		out[i] = NewCode{Serial: first + int64(i), Code: Print(c)}
		if base != "" {
			out[i].URL = base + "/check?code=" + c
		}
	}
	return out, b, nil
}

// Import takes in codes that are already printed, one in a line. Codes that can
// be guessed are refused.
func (s *Service) Import(actor string, batchID int64, raw string) (int, error) {
	var codes []string
	seen := map[string]int{}
	for i, line := range strings.FieldsFunc(strings.TrimPrefix(raw, "\ufeff"), func(r rune) bool { return r == '\n' || r == '\r' }) {
		cell, _, _ := strings.Cut(strings.NewReplacer(";", ",", "\t", ",").Replace(line), ",")
		cell = strings.Trim(strings.TrimSpace(cell), `"`)
		if cell == "" || i == 0 && strings.EqualFold(cell, "code") {
			continue
		}
		c := Normalise(cell)
		if len(c) < minImport || len(c) > maxImport {
			return 0, fault.Invalid("codes", "Line %d: a code needs %d to %d letters and digits. Shorter ones can be guessed.", i+1, minImport, maxImport)
		}
		if at, dup := seen[c]; dup {
			return 0, fault.Invalid("codes", "Line %d is the same code as line %d.", i+1, at)
		}
		seen[c] = i + 1
		codes = append(codes, c)
		if len(codes) > MaxCodes {
			return 0, fault.Invalid("codes", "Import at most %d codes at a time.", MaxCodes)
		}
	}
	if len(codes) == 0 {
		return 0, fault.Invalid("codes", "There are no codes in the file.")
	}
	if a, b, found := running(codes); found {
		return 0, fault.Invalid("codes", "The codes in lines %d and %d differ only at the end. Codes with a running number can be guessed and are not accepted.", seen[a], seen[b])
	}
	s.minting.Lock()
	defer s.minting.Unlock()
	for _, c := range codes {
		if _, taken := s.index.find(hashOf(c)); taken {
			return 0, fault.Invalid("codes", "The code in line %d is already registered.", seen[c])
		}
	}
	_, _, _, err := s.addCodes(actor, batchID, codes, true)
	return len(codes), err
}

// running finds two codes that are the same except for their last four
// characters. Random codes of ten or more characters practically never are.
func running(codes []string) (a, b string, found bool) {
	list := append([]string(nil), codes...)
	sort.Strings(list)
	for i := 1; i < len(list); i++ {
		if len(list[i]) == len(list[i-1]) && list[i][:len(list[i])-4] == list[i-1][:len(list[i])-4] {
			return list[i-1], list[i], true
		}
	}
	return "", "", false
}

// addCodes stores the hashes and moves the counter of the batch.
func (s *Service) addCodes(actor string, batchID int64, codes []string, imported bool) (b Batch, first int64, base string, err error) {
	var added []block
	err = s.db.Update(func(tx *store.Tx) error {
		var err error
		if b, err = s.batches.Get(tx, batchID); err != nil {
			return err
		}
		if b.Status != Draft {
			return fault.Invalid("", "Batch %s is %s. Add codes before the release, or start another batch.", b.Number, strings.ToLower(b.StatusText()))
		}
		if b.Count+int64(len(codes)) > maxBatch {
			return fault.Invalid("count", "A batch can have at most %d codes.", maxBatch)
		}
		first, base, added = b.Count+1, s.config(tx).PublicURL, nil
		for from := 0; from < len(codes); from += blockSize {
			part := codes[from:min(from+blockSize, len(codes))]
			x := block{BatchID: batchID, First: first + int64(from), Hashes: make([]byte, 0, 16*len(part))}
			for _, c := range part {
				h := hashOf(c)
				x.Hashes = append(x.Hashes, h[:]...)
			}
			if err := s.blocks.Insert(tx, &x); err != nil {
				return err
			}
			added = append(added, x)
		}
		b.Count += int64(len(codes))
		b.Imported = b.Imported || imported
		if err := s.batches.Update(tx, &b); err != nil {
			return err
		}
		what := "codes created"
		if imported {
			what = "codes imported"
		}
		return s.audit.Add(tx, actor, what, "batch", batchID, fmt.Sprintf("%d codes, numbers %d to %d", len(codes), first, b.Count))
	})
	if err != nil {
		return b, 0, "", err
	}
	for _, x := range added {
		s.index.add(x)
	}
	return b, first, base, nil
}

func checkURL(text string) error {
	if text == "" {
		return nil
	}
	u, err := url.Parse(text)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return fault.Invalid("public_url", "Enter a full address such as https://check.example.com.")
	}
	return nil
}
