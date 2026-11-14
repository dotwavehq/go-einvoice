package cii

import (
	einvoice "github.com/dotwavehq/go-einvoice"
	"github.com/shopspring/decimal"
)

// electronicAddress builds the party's electronic address (BT-34/BT-49). It uses
// the explicit ElectronicAddress, falling back to Contact.Email; the scheme
// defaults to "EM" (email). Returns nil when no address is available.
func electronicAddress(p einvoice.Party) *UniversalCommunication {
	addr, scheme := p.ElectronicAddress, p.ElectronicAddressScheme
	if addr == "" && p.Contact != nil {
		addr = p.Contact.Email
	}
	if addr == "" {
		return nil
	}
	if scheme == "" {
		scheme = "EM"
	}
	return &UniversalCommunication{URIID: &IDWithScheme{Value: addr, SchemeID: scheme}}
}

// fmtAmount2 formats a decimal to "123.45" (2 decimal places).
func fmtAmount2(d decimal.Decimal) string {
	return d.StringFixed(2)
}

// fmtPrice formats a unit price (BT-146). EN 16931 does not limit its
// decimals, and a price cut to two places no longer multiplies to the line
// net (1.234 × 12.3456). At least two, at most eight places.
func fmtPrice(d decimal.Decimal) string {
	d = d.Round(8)
	places := int32(2)
	if e := -d.Exponent(); e > places {
		places = e
	}
	s := d.StringFixed(places)
	for places > 2 && s[len(s)-1] == '0' {
		s = s[:len(s)-1]
		places--
	}
	return s
}

// fmtQty formats a quantity
func fmtQty(d decimal.Decimal) string {
	return d.StringFixed(4)
}
