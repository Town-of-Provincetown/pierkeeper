package permits

import (
	"io"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
)

// FeeSheetTemplateHeaders lists the columns of the downloadable fee-sheet CSV template.
var FeeSheetTemplateHeaders = []string{
	"name",
	"description",
	"price",
	"pricingMode",
	"minimumCharge",
	"requiresVessel",
	"billingPeriod",
	"expirationMode",
	"expirationIntervalMonths",
	"renewable",
	"renewalGraceDays",
	"glCode",
	"spatialMode",
	"standardConditions",
	"requiredFields",
}

// WriteFeeSheetTemplateCSV streams a sanitized CSV fee-sheet template with headers and example rows.
func WriteFeeSheetTemplateCSV(w io.Writer) error {
	cw := csv.NewWriter(w)
	if err := cw.WriteHeader(FeeSheetTemplateHeaders); err != nil {
		return err
	}
	examples := [][]string{
		{
			"Kayak Rack",
			"Seasonal kayak storage rack",
			"120.00",
			"flat",
			"0.00",
			"false",
			"seasonal",
			"billing_period",
			"0",
			"true",
			"14",
			"4200-KAYAK",
			"inventory",
			"Keep rack area clear.",
			"Vessel color:text",
		},
		{
			"Transient Slip",
			"Per-foot nightly dockage",
			"4.50",
			"per_foot",
			"50.00",
			"true",
			"daily",
			"billing_period",
			"0",
			"false",
			"0",
			"4100-SLIPS",
			"inventory",
			"Check in with the harbormaster on VHF Ch 9.",
			"Insurance certificate:document, Boat length:number",
		},
	}
	for _, row := range examples {
		if err := cw.WriteRow(row); err != nil {
			return err
		}
	}
	return cw.Flush()
}
