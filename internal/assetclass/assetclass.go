// Package assetclass maps a security to one canonical asset class, using
// whatever is known about it: its normalized type, the source's own
// classification, its name, and (when available) market-data metadata
// looked up by ticker.
//
// The class IDs match the projection buckets in web/src/projection.ts.
package assetclass

import (
	"regexp"
	"strings"
)

// Canonical class IDs.
const (
	USStocks    = "us_stocks"
	IntlStocks  = "intl_stocks"
	Bonds       = "bonds"
	Cash        = "cash"
	TargetDate  = "target_date"
	SingleStock = "single_stock"
	Other       = "other"
)

// Labels are display names for each class.
var Labels = map[string]string{
	USStocks:    "US stocks",
	IntlStocks:  "International stocks",
	Bonds:       "Bonds",
	Cash:        "Cash & stable value",
	TargetDate:  "Target-date / balanced",
	SingleStock: "Individual & company stock",
	Other:       "Other",
}

// Label returns the display name for id, or id itself if unknown.
func Label(id string) string {
	if l, ok := Labels[id]; ok {
		return l
	}
	return id
}

// Patterns cover both plain English names and the abbreviated names market
// data vendors use (e.g. OpenFIGI's "VANGUARD TTL BD MKT IDX-ADM",
// "VANGUARD TRGT RTRM 2055-INV", "VANGUARD FEDERAL MONEY MRKT"). They are
// checked in this order, so e.g. "INT-TERM TREAS" matches bonds before the
// "INT" (international) pattern can.
var (
	reCash   = regexp.MustCompile(`stable value|money m|money mrkt|\bmmkt\b|\bmmf\b|\bcash\b|cash reserves|\bsweep\b`)
	reTarget = regexp.MustCompile(`target|\btrgt\b|\brtrm\b|retirement 20\d\d|lifecycle|lifepath|life ?strat|balanced|\bbal\b|wellington|wellesley|\bstar\b|asset alloc|fund of funds`)
	reBonds  = regexp.MustCompile(`bond|\bbd\b|\bbnd\b|treas|\btsy\b|tax.?exempt|\btx.?ex\b|\bmuni?\b|municipal|fixed inc|\btips\b|infl(ation)?.?prot|aggregate|\bagg\b|\bgovt?\b|government|corporate|\bcorp bd\b|high yield|\bhy\b|investment.?grade|\binv gr\b|mortgage|\bgnma\b|short.?term invest|ultra.?short`)
	reIntl   = regexp.MustCompile(`intl|international|\bint\b|ex.?us|ex.?u\.s|developed|\bdev mkt|emerging|\bem\b|\bemg\b|\bemrg|foreign|world|global|pacific|europe|\beafe\b|\basia\b|\bjapan\b|\bchina\b`)
	reStocks = regexp.MustCompile(`stock|\bstk\b|equity|\beq\b|index|\bidx\b|s&p|\b500\b|growth|\bgr\b|value|\bval\b|russell|total market|\bttl\b.*\bmkt\b|small|mid|large|\bcap\b|dividend|\bdiv\b|nasdaq|\bqqq\b|real estate|\breit\b|sector|\btech|health|energy|financial|utilities`)
)

// Metadata is the part of market-data metadata that informs the class.
// Every field is optional.
type Metadata struct {
	// QuoteType is the normalized instrument type: stock, etf,
	// mutual_fund, money_market, ...
	QuoteType string
	// RawType is the vendor's own type label, e.g. OpenFIGI "Fund of Funds".
	RawType     string
	Name        string
	Description string
}

// FromMetadata classifies from looked-up metadata alone. It returns "" when
// the metadata doesn't settle the question.
func FromMetadata(m Metadata) string {
	qt := strings.ToLower(m.QuoteType)
	if qt == "stock" {
		return SingleStock
	}
	if qt == "money_market" {
		return Cash
	}
	if qt == "" && m.Name == "" && m.Description == "" && m.RawType == "" {
		return ""
	}
	text := strings.ToLower(m.Name + " " + m.RawType + " " + m.Description)
	if c := fromText(text); c != "" {
		return c
	}
	switch qt {
	case "etf", "mutual_fund", "fund":
		// A fund whose name says nothing more specific: most are US equity.
		return USStocks
	}
	return ""
}

// Input is everything known about a holding's security.
type Input struct {
	// SecurityType is the ingest.SecurityType (stock, etf, mutual_fund, ...).
	SecurityType string
	// SourceClass is the source's own asset class, e.g. "Stocks--US Stocks".
	SourceClass string
	Name        string
	Unvested    bool
	// MetaClass is FromMetadata's result, stored when the metadata was
	// fetched ("" when unknown).
	MetaClass string
}

// Classify picks the canonical class. Unvested awards and plain stocks are
// individual stock; then metadata wins; then the source's own class and
// the name are matched against the patterns.
func Classify(in Input) string {
	if in.Unvested || in.SecurityType == "stock" {
		return SingleStock
	}
	if in.MetaClass != "" {
		return in.MetaClass
	}
	if in.SecurityType == "money_market" || in.SecurityType == "cash" {
		return Cash
	}
	if in.SecurityType == "bond" || in.SecurityType == "cd" {
		return Bonds
	}
	if c := fromText(strings.ToLower(in.SourceClass + " " + in.Name)); c != "" {
		return c
	}
	if in.SecurityType == "mutual_fund" || in.SecurityType == "etf" {
		return USStocks
	}
	return Other
}

func fromText(text string) string {
	switch {
	case reCash.MatchString(text):
		return Cash
	case reTarget.MatchString(text):
		return TargetDate
	case reBonds.MatchString(text):
		return Bonds
	case reIntl.MatchString(text):
		return IntlStocks
	case reStocks.MatchString(text):
		return USStocks
	}
	return ""
}
