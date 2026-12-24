package assetclass

import "testing"

func TestClassifyNames(t *testing.T) {
	// Names as sources and OpenFIGI write them (public fund names, no user data).
	cases := []struct {
		in   Input
		want string
	}{
		{Input{SecurityType: "mutual_fund", Name: "VANGUARD 500 INDEX ADMIRAL CL"}, USStocks},
		{Input{SecurityType: "mutual_fund", Name: "VANGUARD MUN BOND TAX EXEMPT INDEX ADMIRAL CL"}, Bonds},
		{Input{SecurityType: "etf", Name: "VANGUARD RUSSELL 1000 GROWTH INDEX FUND ETF"}, USStocks},
		{Input{SecurityType: "money_market", Name: "VANGUARD FEDERAL MONEY MARKET INVESTOR CL"}, Cash},
		{Input{SecurityType: "mutual_fund", Name: "U.S Stock Market - Index", SourceClass: "Stocks--US Stocks"}, USStocks},
		{Input{SecurityType: "mutual_fund", Name: "International Index Fund", SourceClass: "Stocks--International Stocks"}, IntlStocks},
		{Input{SecurityType: "mutual_fund", Name: "Stable Value Fund", SourceClass: "Stable Value"}, Cash},
		{Input{SecurityType: "mutual_fund", Name: "VANGUARD TARGET RETIREMENT 2055 FUND"}, TargetDate},
		{Input{SecurityType: "stock", Name: "XYZ"}, SingleStock},
		{Input{SecurityType: "etf", Name: "XYZ", Unvested: true}, SingleStock},
		{Input{SecurityType: "unknown", Name: "Something"}, Other},
		// Metadata wins over the name.
		{Input{SecurityType: "mutual_fund", Name: "VANGUARD 500 INDEX", MetaClass: Bonds}, Bonds},
	}
	for _, c := range cases {
		if got := Classify(c.in); got != c.want {
			t.Errorf("Classify(%+v) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestFromMetadata(t *testing.T) {
	cases := []struct {
		m    Metadata
		want string
	}{
		{Metadata{QuoteType: "mutual_fund", RawType: "Open-End Fund", Name: "VANGUARD TTL BD MKT IDX-ADM"}, Bonds},
		{Metadata{QuoteType: "money_market", Name: "VANGUARD FEDERAL MONEY MRKT"}, Cash},
		{Metadata{QuoteType: "mutual_fund", RawType: "Open-End Fund", Name: "VANGUARD TTL INT ST IDX-ADM"}, IntlStocks},
		{Metadata{QuoteType: "mutual_fund", RawType: "Fund of Funds", Name: "VANGUARD TRGT RTRM 2055-INV"}, TargetDate},
		{Metadata{QuoteType: "mutual_fund", RawType: "Open-End Fund", Name: "VANGUARD INT-TERM TREAS IDX-ADM"}, Bonds},
		{Metadata{QuoteType: "etf", RawType: "ETP", Name: "VANGUARD TOTAL BOND MARKET"}, Bonds},
		{Metadata{QuoteType: "etf", RawType: "ETP", Name: "VANGUARD TAX-EXEMPT BOND ETF"}, Bonds},
		{Metadata{QuoteType: "etf", RawType: "ETP", Name: "VANGUARD FTSE EMERGING MARKE"}, IntlStocks},
		{Metadata{QuoteType: "etf", RawType: "ETP", Name: "INVESCO QQQ TRUST SERIES 1"}, USStocks},
		{Metadata{QuoteType: "etf", RawType: "ETP", Name: "SOME FUND TRUST"}, USStocks},
		{Metadata{QuoteType: "stock", RawType: "Common Stock", Name: "INTL BUSINESS MACHINES CORP"}, SingleStock},
		{Metadata{}, ""},
		{Metadata{QuoteType: "warrant", Name: "XYZ WTS"}, ""},
	}
	for _, c := range cases {
		if got := FromMetadata(c.m); got != c.want {
			t.Errorf("FromMetadata(%+v) = %q, want %q", c.m, got, c.want)
		}
	}
}
