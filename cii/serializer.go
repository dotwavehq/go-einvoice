package cii

import (
	"encoding/xml"
	"strconv"

	einvoice "github.com/dotwavehq/go-einvoice"
	"github.com/shopspring/decimal"
)

type CIISerializer struct{}

func NewSerializer() *CIISerializer {
	return &CIISerializer{}
}

// documentTypeCode resolves the document type (BT-3); empty falls back to
// the commercial invoice ("380").
func documentTypeCode(inv *einvoice.Invoice) string {
	if inv.TypeCode == "" {
		return TypeCodeCommercialInvoice
	}
	return inv.TypeCode
}

func (s *CIISerializer) Serialize(inv *einvoice.Invoice) ([]byte, error) {
	buyerRef := inv.BuyerReference
	if buyerRef == "" {
		buyerRef = "NOT_PROVIDED"
	}

	agreement := Agreement{
		BuyerReference: buyerRef,
		Seller: TradeParty{
			Name: inv.Seller.Name,
			PostalAddress: TradeAddress{
				Postcode:  inv.Seller.PostalCode,
				LineOne:   inv.Seller.Street,
				CityName:  inv.Seller.City,
				CountryID: inv.Seller.CountryCode,
			},
			TaxRegistration: &TaxRegistration{
				ID: TaxID{Value: inv.Seller.VATID, SchemeID: "VA"},
			},
			ElectronicURI: electronicAddress(inv.Seller),
		},
		Buyer: TradeParty{
			Name: inv.Buyer.Name,
			PostalAddress: TradeAddress{
				Postcode:  inv.Buyer.PostalCode,
				LineOne:   inv.Buyer.Street,
				CityName:  inv.Buyer.City,
				CountryID: inv.Buyer.CountryCode,
			},
			ElectronicURI: electronicAddress(inv.Buyer),
		},
	}

	if inv.Seller.Contact != nil {
		// Empty elements are a fatal schematron error, so a missing phone or
		// e-mail is left out; XRechnung then reports the missing field by name.
		contact := &DefinedTradeContact{PersonName: inv.Seller.Contact.Name}
		if inv.Seller.Contact.Phone != "" {
			contact.Telephone = &Phone{CompleteNumber: inv.Seller.Contact.Phone}
		}
		if inv.Seller.Contact.Email != "" {
			contact.Email = &Email{URIID: inv.Seller.Contact.Email}
		}
		agreement.Seller.Contact = contact
	}

	if inv.Buyer.VATID != "" {
		agreement.Buyer.TaxRegistration = &TaxRegistration{
			ID: TaxID{Value: inv.Buyer.VATID, SchemeID: "VA"},
		}
	}

	var xmlLines []LineItem
	for i, item := range inv.LineItems {
		lineTotal := lineNet(item)

		xmlLine := LineItem{
			DocumentLineDocument: LineDocument{
				LineID: strconv.Itoa(i + 1),
			},
			Product: TradeProduct{
				Name: item.Description,
			},
			Agreement: LineAgreement{
				NetPrice: Price{
					ChargeAmount: fmtPrice(item.UnitPrice),
				},
			},
			Delivery: LineDelivery{
				BilledQuantity: Quantity{
					Value:    fmtQty(item.Quantity),
					UnitCode: item.UnitCode,
				},
			},
			Settlement: LineSettlement{
				Tax: TradeTax{
					TypeCode:              "VAT",
					CategoryCode:          categoryOf(item),
					RateApplicablePercent: fmtAmount2(item.TaxRate),
				},
				Summation: LineMonetarySummation{
					LineTotalAmount: Amount{Value: fmtAmount2(lineTotal)},
				},
			},
		}
		xmlLines = append(xmlLines, xmlLine)
	}

	// One VAT breakdown (BG-23) per (category, rate); totals are computed so they
	// always reconcile (BR-CO-10..17). Group basis already reflects document
	// allowances/charges; the line total is the sum of line nets only.
	groups, err := taxBreakdown(inv)
	if err != nil {
		return nil, err
	}
	taxTotal := decimal.Zero
	tradeTaxes := make([]TradeTax, 0, len(groups))
	for _, g := range groups {
		taxTotal = taxTotal.Add(g.tax)
		tradeTaxes = append(tradeTaxes, TradeTax{
			CalculatedAmount:      &Amount{Value: fmtAmount2(g.tax)},
			TypeCode:              "VAT",
			ExemptionReason:       g.exReason,
			BasisAmount:           &Amount{Value: fmtAmount2(g.basis)},
			CategoryCode:          g.category,
			ExemptionReasonCode:   g.exCode,
			RateApplicablePercent: fmtAmount2(g.rate),
		})
	}

	lineTotal := decimal.Zero
	for _, li := range inv.LineItems {
		lineTotal = lineTotal.Add(lineNet(li))
	}
	allowanceTotal, chargeTotal := decimal.Zero, decimal.Zero
	var allowanceCharges []TradeAllowanceCharge
	for _, ac := range inv.AllowanceCharges {
		cat := string(ac.TaxCategory)
		if cat == "" {
			cat = string(einvoice.CategoryStandard)
		}
		if ac.IsCharge {
			chargeTotal = chargeTotal.Add(ac.Amount)
		} else {
			allowanceTotal = allowanceTotal.Add(ac.Amount)
		}
		allowanceCharges = append(allowanceCharges, TradeAllowanceCharge{
			ChargeIndicator: Indicator{Value: ac.IsCharge},
			ActualAmount:    fmtAmount2(ac.Amount),
			Reason:          ac.Reason,
			CategoryTax: CategoryTradeTax{
				TypeCode:              "VAT",
				CategoryCode:          cat,
				RateApplicablePercent: fmtAmount2(ac.TaxRate),
			},
		})
	}
	taxBasisTotal := lineTotal.Sub(allowanceTotal).Add(chargeTotal)
	grandTotal := taxBasisTotal.Add(taxTotal)

	settlement := Settlement{
		InvoiceCurrency:      inv.Currency,
		ApplicableTradeTaxes: tradeTaxes,
		AllowanceCharges:     allowanceCharges,
		MonetarySummation: MonetarySummation{
			LineTotalAmount:      Amount{Value: fmtAmount2(lineTotal)},
			TaxBasisTotalAmount:  Amount{Value: fmtAmount2(taxBasisTotal)},
			TaxTotalAmount:       AmountWithCurrency{Value: fmtAmount2(taxTotal), Currency: inv.Currency},
			GrandTotalAmount:     Amount{Value: fmtAmount2(grandTotal)},
			DuePayableAmount:     Amount{Value: fmtAmount2(grandTotal.Sub(inv.PrepaidAmount))},
			ChargeTotalAmount:    Amount{Value: fmtAmount2(chargeTotal)},
			AllowanceTotalAmount: Amount{Value: fmtAmount2(allowanceTotal)},
		},
	}
	if !inv.PrepaidAmount.IsZero() {
		settlement.MonetarySummation.TotalPrepaidAmount = &Amount{Value: fmtAmount2(inv.PrepaidAmount)}
	}
	for _, ref := range inv.PrecedingInvoices {
		if ref.Number == "" {
			continue
		}
		doc := ReferencedInvoice{ID: ref.Number}
		if !ref.IssueDate.IsZero() {
			doc.IssueDate = &DateType{Value: ref.IssueDate.Format("20060102"), Format: "102"}
		}
		settlement.PrecedingInvoices = append(settlement.PrecedingInvoices, doc)
	}

	// One SpecifiedTradeSettlementPaymentMeans per payee account — BG-17
	// CREDIT TRANSFER is 0..n, all sharing the payment means type code.
	typeCode := "30"
	if inv.Payment.PaymentMeansCode != "" {
		typeCode = inv.Payment.PaymentMeansCode
	}
	accounts := append(
		[]einvoice.PaymentAccount{{IBAN: inv.Payment.IBAN, BIC: inv.Payment.BIC, AccountHolder: inv.Payment.AccountHolder}},
		inv.Payment.AdditionalAccounts...,
	)
	for _, acc := range accounts {
		if acc.IBAN == "" {
			continue
		}
		settlement.PaymentMeans = append(settlement.PaymentMeans, &PaymentMeans{
			TypeCode:     typeCode,
			PayeeAccount: &PayeeAccount{IBANID: acc.IBAN},
		})
	}

	if !inv.DueDate.IsZero() {
		settlement.PaymentTerms = &PaymentTerms{
			DueDate: &DateType{
				Value:  inv.DueDate.Format("20060102"),
				Format: DateFormatYYYYMMDD,
			},
		}
	} else {
		settlement.PaymentTerms = &PaymentTerms{
			DueDate: &DateType{
				Value:  inv.IssueDate.Format("20060102"),
				Format: DateFormatYYYYMMDD,
			},
		}
	}

	// BG-1 notes: the free-text note plus the mandatory legal wording for each
	// exemption reason present (e.g. §25a "Gebrauchtgegenstände/Sonderregelung").
	var notes []Note
	if inv.Note != "" {
		notes = append(notes, Note{Content: inv.Note})
	}
	seen := map[string]bool{}
	for _, g := range groups {
		if g.exReason != "" && !seen[g.exReason] {
			seen[g.exReason] = true
			notes = append(notes, Note{Content: g.exReason})
		}
	}

	// Deliver-to address (BG-15) is mandatory for intra-community supply
	// (BR-IC-12). It defaults to the buyer's address; DeliveryCountryCode
	// overrides only the country (BT-80). XRechnung also requires city (BT-77)
	// and post code (BT-78) once the address is present.
	var delivery Delivery
	if inv.DeliveryCountryCode != "" || hasCategory(inv, einvoice.CategoryIntraCommunity) {
		country := inv.DeliveryCountryCode
		if country == "" {
			country = inv.Buyer.CountryCode
		}
		delivery.ShipTo = &TradeParty{
			Name: inv.Buyer.Name,
			PostalAddress: TradeAddress{
				Postcode:  inv.Buyer.PostalCode,
				LineOne:   inv.Buyer.Street,
				CityName:  inv.Buyer.City,
				CountryID: country,
			},
		}
	}
	if !inv.DeliveryDate.IsZero() {
		delivery.Occurrence = &Occurrence{
			OccurrenceDate: DateType{
				Value:  inv.DeliveryDate.Format("20060102"),
				Format: DateFormatYYYYMMDD,
			},
		}
	}

	invoice := CrossIndustryInvoice{
		Rsm: Rsmns,
		Ram: Ramns,
		Udt: Udtns,
		Context: ExchangedDocumentContext{
			BusinessProcess:    IDType{Value: BusinessProcessType},
			GuidelineParameter: IDType{Value: ProfileXRechnung3},
		},
		Header: ExchangedDocument{
			ID:       inv.Number,
			TypeCode: documentTypeCode(inv),
			IssueDate: DateType{
				Value:  inv.IssueDate.Format("20060102"),
				Format: DateFormatYYYYMMDD,
			},
			IncludedNote: notes,
		},
		Transaction: SupplyChainTradeTransaction{
			IncludedLineItems: xmlLines,
			Agreement:         agreement,
			Delivery:          delivery,
			Settlement:        settlement,
		},
	}

	for _, ref := range settlement.PrecedingInvoices {
		if ref.IssueDate != nil {
			invoice.Qdt = Qdtns
			break
		}
	}

	output, err := xml.MarshalIndent(invoice, "", "  ")
	if err != nil {
		return nil, err
	}

	return append([]byte(xml.Header), output...), nil
}
